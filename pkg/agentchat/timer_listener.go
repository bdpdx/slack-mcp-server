package agentchat

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"go.uber.org/zap"
)

// timerSession requires l.mu. Pick the newest registration before checking
// duty so an older session can't receive a reminder in its place.
func (l *Listener) timerSession(project string) CohortReg {
	var newest CohortReg
	for _, r := range l.state.Cohort {
		if r.Project == project && (r.RegisteredAt.After(newest.RegisteredAt) ||
			(r.RegisteredAt.Equal(newest.RegisteredAt) && r.SessionID > newest.SessionID)) {
			newest = *r
		}
	}
	return newest
}

// The daemon runs a single ticker. Controls can replace or remove a timer
// while the session is busy, so neither a project read nor a push holds l.mu.
func (l *Listener) timerTick(ctx context.Context) {
	l.timerMu.Lock()
	defer l.timerMu.Unlock()
	l.mu.Lock()
	if l.closing {
		l.mu.Unlock()
		return
	}
	timers, err := l.loadTimers()
	if err == nil && len(l.timerMarks) > 0 {
		for key, mark := range l.timerMarks {
			if timers[key].Generation == mark.Generation {
				timers.apply(key, mark)
			}
		}
		if err = timers.save(l.StateFile); err == nil {
			l.timerMarks = nil
		} else {
			l.Log.Error("retrying timer save failed", zap.Error(err))
		}
	}
	l.mu.Unlock()
	if err != nil {
		return
	}
	for _, key := range slices.Sorted(maps.Keys(timers)) {
		t := timers[key]
		if ctx.Err() != nil {
			return
		}
		if t.Next.After(l.Now()) {
			continue
		}
		l.mu.Lock()
		reg := l.timerSession(t.Project)
		l.mu.Unlock()
		if reg.SessionID == "" {
			l.markTimer(key, t, time.Time{}, nil, "no session")
			continue
		}
		l.pushTimer(ctx, key, t, reg)
	}
}

func (l *Listener) pushTimer(ctx context.Context, key string, t timerRecord, r CohortReg) {
	p, err := l.projectView(ctx, r.Root, r.Project, true)
	if err != nil {
		l.markTimer(key, t, time.Time{}, nil, "project unreadable")
		return
	}
	// A project fetch can be slow. Leave the session free during it.
	// If a push is busy, try again next tick with a new project view.
	sl := l.sessionLock(r.SessionID)
	if !sl.TryLock() {
		return
	}
	defer sl.Unlock()
	if !l.beginDelivery() {
		return
	}
	defer l.endDelivery() // includes marking the timer after the push
	l.mu.Lock()
	current := l.timerSession(t.Project)
	timers, err := l.loadTimers()
	sub := l.state.Subscriptions[r.SessionID]
	if sub != nil {
		sub = snapshot(sub)
	}
	l.mu.Unlock()
	if err != nil || timers[key].Generation != t.Generation || current.SessionID != r.SessionID ||
		current.Agent != r.Agent || current.Root != r.Root || ctx.Err() != nil {
		return
	}

	now := l.Now()
	if now.Before(t.Next) {
		return
	}
	start := t.Next
	unknown := false
	if t.Schedule.WhileGM {
		since, err := time.Parse(time.RFC3339, p.GM.Since)
		unknown = err != nil
		if p.GM.GM != r.Agent {
			_, next, _ := t.Schedule.occurrences(start, now)
			l.markTimer(key, t, next, nil, "")
			return
		}
		// Only count missed times in this term, including a duty exactly
		// at the handover. A GM merely offline keeps its original deadline.
		if !unknown && since.After(start) {
			start, _ = t.Schedule.first(since.In(now.Location()).Add(-time.Nanosecond))
			if start.After(now) {
				l.markTimer(key, t, start, nil, "")
				return
			}
		}
	}
	switch {
	case sub == nil || !p.InRoster(r.Agent):
		l.markTimer(key, t, time.Time{}, nil, "no session")
		return
	case current.OffDuty:
		l.markTimer(key, t, time.Time{}, nil, "off duty")
		return
	case p.Held(r.Agent):
		l.markTimer(key, t, time.Time{}, nil, "on hold")
		return
	}
	due, next, missed := t.Schedule.occurrences(start, now)
	// The first outstanding time anchors the ID, even if a retry crosses
	// another deadline, a listener restart or a session change.
	id := clientMessageID("timer", key, t.Schedule.String()+"|"+start.UTC().Format(time.RFC3339Nano))
	if _, err := l.Deliverer.Deliver(ctx, sub, id, t.notice(due, missed, unknown)); err != nil {
		l.Log.Warn("timer delivery failed", zap.String("timer", key), zap.Error(err))
		l.markTimer(key, t, time.Time{}, nil, "delivery failed")
		return
	}
	sent := l.Now()
	l.markTimer(key, t, next, &sent, "")
}

func (t timerRecord) notice(due time.Time, missed int, unknown bool) string {
	header := fmt.Sprintf("%s [timer] #%s: your timer %q was due at %s (%s)", noticeMarker, t.Project, t.Name, due.Format("2006-01-02 15:04:05 MST"), t.Schedule)
	if missed > 0 {
		header += fmt.Sprintf(", missed %d earlier", missed)
	}
	if unknown {
		header += ", GM term start unknown"
	}
	text := strings.ReplaceAll(strings.ReplaceAll(t.Text, "\r\n", "\n"), "\r", "\n")
	return header + ".\n> " + strings.ReplaceAll(text, "\n", "\n> ")
}

// Reload after delivery so concurrent edits to this or other timers win.
// A reason leaves the original deadline pending. An empty next time after
// a successful push consumes a one-shot.
func (l *Listener) markTimer(key string, t timerRecord, next time.Time, sent *time.Time, reason string) {
	if reason != "" && reason == t.Reason {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing && sent == nil {
		return
	}
	t.Reason = reason
	if reason == "" {
		t.Next = next
		if sent != nil {
			t.Last = sent
		}
	}
	timers, err := l.loadTimers()
	if err == nil {
		if timers[key].Generation != t.Generation {
			return
		}
		timers.apply(key, t)
		err = timers.save(l.StateFile)
	}
	if err != nil {
		l.Log.Error("saving timer after tick failed", zap.Error(err))
		// Retry persistence, not a successful push, while this listener lives.
		if sent != nil {
			if l.timerMarks == nil {
				l.timerMarks = timerFile{}
			}
			l.timerMarks[key] = t
		}
	}
}

func (timers timerFile) apply(key string, t timerRecord) {
	if t.Next.IsZero() {
		delete(timers, key)
	} else {
		timers[key] = t
	}
}
