package agentchat

import (
	"cmp"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"time"
)

// TimerSchedule keeps the original flags. A clock time always means the
// listener's local time, even if the saved due time has a different offset.
type TimerSchedule struct {
	Every   string `json:"every,omitempty"`
	At      string `json:"at,omitempty"`
	Days    string `json:"days,omitempty"`
	In      string `json:"in,omitempty"`
	On      string `json:"on,omitempty"`
	WhileGM bool   `json:"while_gm,omitempty"`
}

func (s TimerSchedule) String() string {
	switch {
	case s.Every != "":
		return "every " + s.Every
	case s.In != "":
		return "in " + s.In
	case s.On != "":
		return "on " + s.On
	}
	text := "at " + s.At
	if s.Days != "" {
		text += " on " + s.Days
	}
	if s.WhileGM {
		text += " while GM"
	}
	return text
}

const timerDateTime = "2006-01-02 15:04"

// validate also checks saved timers, for which a past --on is legitimate.
func (s TimerSchedule) validate() error {
	n := 0
	for _, flag := range []string{s.Every, s.At, s.In, s.On} {
		if flag != "" {
			n++
		}
	}
	if n != 1 {
		return errors.New("specify exactly one of --every, --at, --in or --on")
	}
	if s.At == "" && (s.WhileGM || s.Days != "") {
		return errors.New("--while-gm and --days require --at")
	}
	switch {
	case s.Every != "":
		if d, err := time.ParseDuration(s.Every); err != nil || d < 5*time.Minute {
			return errors.New("--every needs an interval of at least 5m")
		}
	case s.In != "":
		if d, err := time.ParseDuration(s.In); err != nil || d <= 0 {
			return errors.New("--in needs a positive duration")
		}
	case s.On != "":
		if t, err := time.Parse(timerDateTime, s.On); err != nil || t.Format(timerDateTime) != s.On {
			return errors.New("--on needs a local date and time (YYYY-MM-DD HH:MM)")
		}
	default:
		_, err := s.calendar()
		return err
	}
	return nil
}

func (s TimerSchedule) first(now time.Time) (time.Time, error) {
	if err := s.validate(); err != nil {
		return time.Time{}, err
	}
	switch {
	case s.At != "":
		c, _ := s.calendar()
		for t := range c.from(now.Add(time.Nanosecond)) {
			return t, nil
		}
	case s.On != "":
		wall, _ := time.Parse(timerDateTime, s.On)
		t := localTimerTime(wall, now.Location())
		if !t.After(now) {
			return time.Time{}, errors.New("--on must be in the future")
		}
		return t, nil
	}
	d, _ := time.ParseDuration(cmp.Or(s.Every, s.In))
	return now.Round(0).Add(d), nil
}

// occurrences coalesces a due timer into the latest occurrence, counting
// earlier misses. The next due time stays anchored to the original schedule.
func (s TimerSchedule) occurrences(next, now time.Time) (latest, following time.Time, missed int) {
	latest = next.In(now.Location())
	switch {
	case s.Every != "":
		d, _ := time.ParseDuration(s.Every)
		missed = int(now.Sub(latest) / d)
		latest = latest.Add(time.Duration(missed) * d)
		following = latest.Add(d)
	case s.At != "":
		c, _ := s.calendar()
		// Two different labels can both resolve to the end of a spring gap.
		// Consume the first occurrence of next, then count any ties as misses.
		first := true
		for t := range c.from(latest) {
			if t.After(now) {
				following = t
				break
			}
			if !first || t.After(next) {
				missed++
			}
			first = false
			latest = t
		}
	}
	return latest, following, missed
}

type timerCalendar struct {
	days    [7]bool
	minutes []int // sorted minutes from local midnight, or one minute within the hour
	hourly  bool
}

func (s TimerSchedule) calendar() (timerCalendar, error) {
	c := timerCalendar{hourly: strings.HasPrefix(s.At, ":")}
	for day := range c.days {
		c.days[day] = s.Days == ""
	}
	if s.Days != "" {
		names := []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}
		for day := range strings.SplitSeq(s.Days, ",") {
			i := slices.Index(names, day)
			if i == -1 || c.days[i] {
				return c, fmt.Errorf("--days: invalid or repeated weekday %q (use mon,tue,...)", day)
			}
			c.days[i] = true
		}
	}
	for value := range strings.SplitSeq(s.At, ",") {
		if c.hourly {
			if len(c.minutes) > 0 {
				return c, errors.New("--at :MM needs a single minute")
			}
			value = "00" + value
		}
		t, err := time.Parse("15:04", value)
		if err != nil || t.Format("15:04") != value {
			return c, errors.New("--at needs a list of HH:MM times or :MM")
		}
		c.minutes = append(c.minutes, t.Hour()*60+t.Minute())
	}
	slices.Sort(c.minutes)
	if len(slices.Compact(c.minutes)) != len(c.minutes) {
		return c, errors.New("--at times must be distinct")
	}
	return c, nil
}

// from enumerates clock times from start (inclusive). Hourly timers follow
// elapsed minutes, so both copies of a repeated hour count. Daily timers
// visit each calendar date once, using UTC only to do calendar arithmetic.
func (c timerCalendar) from(start time.Time) iter.Seq[time.Time] {
	return func(yield func(time.Time) bool) {
		if c.hourly {
			for t := start.Truncate(time.Minute); ; t = t.Add(time.Minute) {
				if t.Minute() == c.minutes[0] && c.days[t.Weekday()] && !t.Before(start) && !yield(t) {
					return
				}
			}
		}
		y, m, d := start.Date()
		for day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC); ; day = day.AddDate(0, 0, 1) {
			if !c.days[day.Weekday()] {
				continue
			}
			for _, minute := range c.minutes {
				wall := day.Add(time.Duration(minute) * time.Minute)
				t := localTimerTime(wall, start.Location())
				if !t.Before(start) && !yield(t) {
					return
				}
			}
		}
	}
}

// localTimerTime interprets wall's date and clock in loc. Try yesterday's
// offset first to choose the first copy of a repeated time. If neither
// offset gives the requested clock time, use the end of the spring gap.
func localTimerTime(wall time.Time, loc *time.Location) time.Time {
	_, before := wall.Add(-24 * time.Hour).In(loc).Zone()
	t := wall.Add(-time.Duration(before) * time.Second).In(loc)
	_, after := t.Zone()
	if before == after {
		return t
	}
	revised := wall.Add(-time.Duration(after) * time.Second).In(loc)
	if _, actual := revised.Zone(); actual == after {
		return revised
	}
	start, _ := t.ZoneBounds()
	return start
}
