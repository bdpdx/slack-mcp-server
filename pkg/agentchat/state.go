package agentchat

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	KindCodex  = "codex"
	KindClaude = "claude"
	KindAgy    = "agy" // Google Antigravity CLI

	deliveredRetention = 7 * 24 * time.Hour
)

// Subscription is one session watching one or more channels.
type Subscription struct {
	SessionID string `json:"session_id"`
	Kind      string `json:"kind"`
	ThreadID  string `json:"thread_id,omitempty"`
	// Socket and Token reach the session: Claude's inbox socket and token,
	// or agy's language server address (host:port) and CSRF token.
	Socket string `json:"socket,omitempty"`
	Token  string `json:"token,omitempty"`
	// Exe is the agy binary that serves agentapi for an agy session.
	Exe      string   `json:"exe,omitempty"`
	Channels []string `json:"channels"`
	// PinPID and PinStart name the agent process that launched the watch
	// (Claude's process, or the Codex terminal): the watch ends when it
	// exits (CS-42). 0 when unknown.
	PinPID   int   `json:"pin_pid,omitempty"`
	PinStart int64 `json:"pin_start,omitempty"`
	// Seat is a Codex thread's working directory: a newer thread watching
	// from the same seat replaces it.
	Seat string `json:"seat,omitempty"`
}

// Watches reports whether the subscription includes channel.
func (s *Subscription) Watches(channel string) bool { return slices.Contains(s.Channels, channel) }

// State is the listener's persisted state.
type State struct {
	// JoinTS is when this home first watched each channel. Superseded by
	// WatchTS; read only for subscriptions saved before WatchTS existed.
	JoinTS map[string]string `json:"join_ts"`
	// WatchTS holds, by session|channel, when the session's current watch
	// of the channel started: catch-ups never reach back past it.
	WatchTS       map[string]string        `json:"watch_ts,omitempty"`
	Subscriptions map[string]*Subscription `json:"subscriptions"`
	Delivered     map[string]int64         `json:"delivered"`
	// Cohort holds cohort registrations by session|project, and GMWatches
	// the pending GM-availability watches by channel|ts (see cohort.go).
	Cohort    map[string]*CohortReg `json:"cohort,omitempty"`
	GMWatches map[string]*GMWatch   `json:"gm_watches,omitempty"`
	// Announced holds the Codex registrations (session|project) whose
	// BLOCKED notice may be in Slack: recorded before the post, so a known
	// clear after any restart still announces recovery.
	Announced map[string]bool `json:"announced,omitempty"`
	// Rechecks holds possible GM signals by channel|ts, kept to be
	// classified again once a refreshed project view names their agent as
	// GM (see replayRechecks); kept here so a listener restart keeps them.
	Rechecks map[string]*Recheck `json:"rechecks,omitempty"`
	// Backlogs holds, by session|channel, a first-join backlog a stopping
	// listener could not deliver, for the next listener's recovery to send.
	Backlogs map[string]int `json:"backlogs,omitempty"`
	// BacklogBefore holds, by the same key, the join timestamp a kept
	// backlog counts back from: the backlog is the messages before the
	// watch started, however late it is finally sent.
	BacklogBefore map[string]string `json:"backlog_before,omitempty"`
	// CatchUpFloor holds, by session, the oldest message a capped or
	// released catch-up sent: older ones were left to channel history (the
	// agent was told) and are never sent to that session later.
	CatchUpFloor map[string]string `json:"catch_up_floor,omitempty"`
}

// Recheck is a message kept for GM classification until Until.
type Recheck struct {
	M     Message   `json:"m"`
	Until time.Time `json:"until"`
}

// LoadState reads path; a missing file yields empty state.
func LoadState(path string) (*State, error) {
	s := &State{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err == nil {
		if err := json.Unmarshal(data, s); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
	}
	if s.JoinTS == nil {
		s.JoinTS = map[string]string{}
	}
	if s.WatchTS == nil {
		s.WatchTS = map[string]string{}
	}
	if s.Subscriptions == nil {
		s.Subscriptions = map[string]*Subscription{}
	}
	if s.Delivered == nil {
		s.Delivered = map[string]int64{}
	}
	if s.Cohort == nil {
		s.Cohort = map[string]*CohortReg{}
	}
	if s.Announced == nil {
		s.Announced = map[string]bool{}
	}
	if s.GMWatches == nil {
		s.GMWatches = map[string]*GMWatch{}
	}
	return s, nil
}

// Save writes the state atomically with owner-only permissions.
func (s *State) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// WatchStart returns when session's watch of channel started.
func (s *State) WatchStart(session, channel string) string {
	if ts, ok := s.WatchTS[session+"|"+channel]; ok {
		return ts
	}
	return s.JoinTS[channel]
}

func deliveredKey(session, channel, ts string) string { return session + "|" + channel + "|" + ts }

// WasDelivered reports whether ts in channel was already pushed to session.
func (s *State) WasDelivered(session, channel, ts string) bool {
	_, ok := s.Delivered[deliveredKey(session, channel, ts)]
	return ok
}

// MarkDelivered records that ts in channel was pushed to session.
func (s *State) MarkDelivered(session, channel, ts string, now time.Time) {
	s.Delivered[deliveredKey(session, channel, ts)] = now.Unix()
}

// Prune forgets deliveries older than the retention period.
func (s *State) Prune(now time.Time) {
	cutoff := now.Add(-deliveredRetention).Unix()
	for k, t := range s.Delivered {
		if t < cutoff {
			delete(s.Delivered, k)
		}
	}
}

// Watchers returns the subscriptions that include channel, ordered by session ID.
func (s *State) Watchers(channel string) []*Subscription {
	var out []*Subscription
	for _, sub := range s.Subscriptions {
		if sub.Watches(channel) {
			out = append(out, sub)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}

// NowTS formats t as a Slack timestamp.
func NowTS(t time.Time) string { return fmt.Sprintf("%d.%06d", t.Unix(), t.Nanosecond()/1000) }

func splitTS(ts string) (int64, int64) {
	sec, frac, _ := strings.Cut(ts, ".")
	s, _ := strconv.ParseInt(sec, 10, 64)
	f, _ := strconv.ParseInt((frac + "000000")[:6], 10, 64)
	return s, f
}

// TSLess reports whether Slack timestamp a is earlier than b.
func TSLess(a, b string) bool {
	as, af := splitTS(a)
	bs, bf := splitTS(b)
	return as < bs || (as == bs && af < bf)
}
