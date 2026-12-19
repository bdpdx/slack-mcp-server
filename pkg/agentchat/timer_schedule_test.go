package agentchat

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTimerSchedule(t *testing.T) {
	// Friday. Start just after one of the listed minutes.
	now := time.Date(2026, 12, 18, 8, 57, 12, 345, time.UTC)
	for _, tc := range []struct {
		schedule TimerSchedule
		first    string
		next     string
	}{
		{TimerSchedule{Every: "5m"}, "2026-12-18 09:02:12.000000345", "2026-12-18 09:07:12.000000345"},
		{TimerSchedule{At: "20:57,08:57"}, "2026-12-18 20:57:00", "2026-12-19 08:57:00"},
		{TimerSchedule{At: "08:57", Days: "mon,fri", WhileGM: true}, "2026-12-21 08:57:00", "2026-12-25 08:57:00"},
		{TimerSchedule{At: ":43"}, "2026-12-18 09:43:00", "2026-12-18 10:43:00"},
		{TimerSchedule{At: ":59", Days: "sat"}, "2026-12-19 00:59:00", "2026-12-19 01:59:00"},
		{TimerSchedule{On: "2026-12-19 10:00"}, "2026-12-19 10:00:00", ""},
		{TimerSchedule{In: "20m"}, "2026-12-18 09:17:12.000000345", ""},
	} {
		t.Run(tc.schedule.String(), func(t *testing.T) {
			first, err := tc.schedule.first(now)
			require.NoError(t, err)
			const layout = "2006-01-02 15:04:05.999999999"
			require.Equal(t, tc.first, first.Format(layout))
			latest, following, missed := tc.schedule.occurrences(first, first)
			require.Equal(t, 0, missed)
			require.Equal(t, first, latest)
			if tc.next == "" {
				require.True(t, following.IsZero())
			} else {
				require.Equal(t, tc.next, following.Format(layout))
			}
		})
	}
}

func TestTimerScheduleInvalid(t *testing.T) {
	now := time.Date(2026, 12, 18, 8, 57, 0, 0, time.UTC)
	for _, s := range []TimerSchedule{
		{}, {Every: "1h", In: "10m"}, {At: "08:57", On: "2026-12-19 08:57"},
		{Every: "1h", WhileGM: true}, {In: "10m", WhileGM: true},
		{On: "2026-12-19 10:00", WhileGM: true}, {Every: "1h", Days: "mon"},
		{Every: "1"}, {Every: "4m59s"}, {Every: "0"}, {Every: "5m\n"},
		{In: "0"}, {In: "-1h"}, {In: "noon"}, {In: "1m\r"},
		{At: "8:57"}, {At: "08:60"}, {At: "24:00"}, {At: "00:00,"},
		{At: "00:00,00:00"}, {At: ":60"}, {At: ":43,:12"}, {At: ":43,20:57"},
		{At: "20:57,:43"}, {At: ":3"}, {At: "08:57\n"},
		{At: "08:57", Days: "moon"}, {At: "08:57", Days: "mon,mon"},
		{On: "2026-02-29 10:00"}, {On: "2026-12-19  10:00"}, {On: "2026-12-19 8:00"},
	} {
		require.Error(t, s.validate(), "%+v", s)
		_, err := s.first(now)
		require.Error(t, err, "%+v", s)
	}
	for _, on := range []string{"2026-12-18 08:57", "2026-12-17 08:57"} {
		s := TimerSchedule{On: on}
		require.NoError(t, s.validate(), "a stored one-time reminder can be overdue")
		_, err := s.first(now)
		require.Error(t, err, "a new one must be in the future")
	}
}

func TestTimerScheduleMissed(t *testing.T) {
	then := time.Date(2026, 12, 18, 8, 57, 0, 0, time.UTC)
	now := then.Add(72*time.Hour + 7*time.Minute)
	for _, tc := range []struct {
		s      TimerSchedule
		missed int
		next   time.Time
	}{
		{TimerSchedule{Every: "1h"}, 72, then.Add(73 * time.Hour)},
		{TimerSchedule{At: ":57"}, 72, then.Add(73 * time.Hour)},
		{TimerSchedule{At: "08:57,20:57", Days: "fri,mon"}, 2, then.Add(84 * time.Hour)},
	} {
		latest, following, missed := tc.s.occurrences(then, now)
		require.Equal(t, tc.missed, missed)
		require.Equal(t, then.Add(72*time.Hour), latest)
		require.Equal(t, tc.next, following)
	}
}

func TestTimerScheduleDST(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	const layout = "2006-01-02 15:04 MST"
	for _, tc := range []struct {
		at, start, first, next string
	}{
		{"02:15", "2026-03-08 00:00", "2026-03-08 03:00 PDT", "2026-03-09 02:15 PDT"},
		{"08:57", "2026-03-07 00:00", "2026-03-07 08:57 PST", "2026-03-08 08:57 PDT"},
		{":43", "2026-03-08 01:00", "2026-03-08 01:43 PST", "2026-03-08 03:43 PDT"},
		{"01:30", "2026-11-01 00:00", "2026-11-01 01:30 PDT", "2026-11-02 01:30 PST"},
		{"08:57", "2026-10-31 00:00", "2026-10-31 08:57 PDT", "2026-11-01 08:57 PST"},
		{":43", "2026-11-01 00:59", "2026-11-01 01:43 PDT", "2026-11-01 01:43 PST"},
	} {
		t.Run(tc.first, func(t *testing.T) {
			start, err := time.ParseInLocation(timerDateTime, tc.start, loc)
			require.NoError(t, err)
			s := TimerSchedule{At: tc.at}
			first, err := s.first(start)
			require.NoError(t, err)
			require.Equal(t, tc.first, first.Format(layout))

			// The saved time has only an offset. The listener still knows the zone.
			saved, err := time.Parse(time.RFC3339, first.Format(time.RFC3339))
			require.NoError(t, err)
			_, next, missed := s.occurrences(saved, first)
			require.Equal(t, 0, missed)
			require.Equal(t, tc.next, next.Format(layout))
			latest, _, missed := s.occurrences(saved, next)
			require.Equal(t, 1, missed)
			require.Equal(t, next, latest)
		})
	}
}

func TestTimerScheduleSpringGap(t *testing.T) {
	loc, err := time.LoadLocation("America/Los_Angeles")
	require.NoError(t, err)
	s := TimerSchedule{At: "02:10,02:50,03:00"}
	due, err := s.first(time.Date(2026, 3, 8, 1, 59, 59, 0, loc))
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 3, 8, 3, 0, 0, 0, loc), due)
	latest, next, missed := s.occurrences(due, due)
	require.Equal(t, 2, missed)
	require.Equal(t, due, latest)
	require.Equal(t, time.Date(2026, 3, 9, 2, 10, 0, 0, loc), next)
}
