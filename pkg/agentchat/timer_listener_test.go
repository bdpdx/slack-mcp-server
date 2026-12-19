package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Use real subscriptions, registration, project reads and persistence. Only
// the clock, Slack API and delivery destination are test doubles.
type timerFixture struct {
	t    *testing.T
	l    *Listener
	api  *fakeSlack
	d    *fakeDeliverer
	root string
	now  time.Time
}

func newTimerFixture(t *testing.T) *timerFixture {
	f := &timerFixture{
		t: t, api: newFakeSlack(), d: &fakeDeliverer{}, root: t.TempDir(),
		now: time.Date(2026, 6, 1, 8, 50, 0, 0, time.UTC),
	}
	f.l = newTestListener(t, f.api, f.d)
	f.api.users[f.l.Self.UserID].Profile.DisplayName = "worker"
	f.l.Now = func() time.Time { return f.now }
	writeProject(t, f.root, "proj", "<!-- cohort-succession: leader, worker -->")
	f.register("s1")
	return f
}

func (f *timerFixture) register(session string) {
	f.t.Helper()
	sub := &Subscription{SessionID: session, Kind: KindCodex, ThreadID: session, Channels: []string{"C1"}}
	require.NoError(f.t, f.l.Subscribe(f.t.Context(), sub, 0))
	f.control(ControlRequest{Op: "cohort-register", SessionID: session,
		Cohort: &CohortReg{Project: "proj", Agent: "worker", Root: f.root, Channel: "C1"}})
}

func (f *timerFixture) control(req ControlRequest) ControlResponse {
	f.t.Helper()
	resp := f.l.Control(f.t.Context(), req)
	require.True(f.t, resp.OK, resp.Error)
	return resp
}

func (f *timerFixture) add(schedule TimerSchedule, text string) {
	f.t.Helper()
	f.control(ControlRequest{Op: "timer", SessionID: "s1", Timer: &TimerRequest{
		Action: "add", Project: "proj", Name: "report", Schedule: schedule, Text: text,
	}})
}

func (f *timerFixture) list() []TimerStatus {
	f.t.Helper()
	return f.control(ControlRequest{Op: "timer", Timer: &TimerRequest{Action: "list"}}).Timers
}

func (f *timerFixture) pending(reason string) {
	f.t.Helper()
	rows := f.list()
	require.Len(f.t, rows, 1)
	assert.Equal(f.t, reason, rows[0].Reason)
	assert.Nil(f.t, rows[0].Last)
	assert.False(f.t, rows[0].Next.After(f.now))
	assert.Empty(f.t, f.d.got)
}

func (f *timerFixture) advance(d time.Duration) {
	f.now = f.now.Add(d)
	f.l.timerTick(f.t.Context())
}

func TestTimerAfterSessionChange(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{In: "5m"}, "review report")
	f.l.Unsubscribe("s1", "")
	f.advance(10 * time.Minute)
	f.pending("no session")
	f.register("s2")
	f.advance(0)
	require.Len(t, f.d.got, 1)
	assert.Equal(t, "s2", f.d.got[0].session)
	assert.Contains(t, f.d.got[0].text, "08:55")
	assert.Empty(t, f.list())
}

func TestTimerNewestRegistrationOnly(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{Every: "5m"}, "review report")
	f.advance(time.Minute)
	f.register("new")
	f.advance(4 * time.Minute)
	f.advance(time.Minute)
	require.Len(t, f.d.got, 1)
	assert.Equal(t, "new", f.d.got[0].session)
}

func TestTimerListenerRestart(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{Every: "10m"}, "review report")
	require.True(t, f.l.closeForShutdown(time.Now()))
	f.advance(10 * time.Minute)
	require.Empty(t, f.d.got, "a listener in shutdown must leave the notice for its replacement")
	f.l = restartListener(t, f.l, f.api, f.d)
	f.advance(0)
	require.Len(t, f.d.got, 1)
	require.True(t, f.l.closeForShutdown(time.Now()))
	f.l = restartListener(t, f.l, f.api, f.d)
	f.advance(0)
	require.Len(t, f.d.got, 1, "the successful delivery was saved")
	f.advance(10 * time.Minute)
	require.Len(t, f.d.got, 2)
	assert.NotEqual(t, f.d.got[0].clientID, f.d.got[1].clientID)
}

// Run a control action inside the push to exercise the gap between the
// listener picking a delivery and marking it done, without sleeping.
type timerPush struct {
	*fakeDeliverer
	before func(id string) error
}

func (d timerPush) Deliver(ctx context.Context, sub *Subscription, id, text string) (string, error) {
	if err := d.before(id); err != nil {
		return "", err
	}
	return d.fakeDeliverer.Deliver(ctx, sub, id, text)
}

func TestTimerRetryKeepsID(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{In: "5m"}, "review report")
	var firstID string
	f.l.Deliverer = timerPush{f.d, func(id string) error {
		firstID = id
		return errors.New("temporary failure")
	}}
	f.advance(5 * time.Minute)
	require.NotEmpty(t, firstID)
	f.pending("delivery failed")
	f.l.Unsubscribe("s1", "")
	f.l = restartListener(t, f.l, f.api, f.d)
	f.register("s2")
	f.advance(time.Minute)
	f.advance(time.Minute)
	require.Len(t, f.d.got, 1)
	assert.Equal(t, "s2", f.d.got[0].session)
	assert.Equal(t, firstID, f.d.got[0].clientID)
}

func TestTimerChangeDuringPush(t *testing.T) {
	for _, change := range []string{"remove", "replace", "replace identically"} {
		t.Run(change, func(t *testing.T) {
			f := newTimerFixture(t)
			f.add(TimerSchedule{Every: "5m"}, "original")
			f.l.Deliverer = timerPush{f.d, func(string) error {
				assert.Positive(t, f.l.delivering, "shutdown must wait for an in-progress push")
				switch change {
				case "remove":
					f.control(ControlRequest{Op: "timer", SessionID: "s1", Timer: &TimerRequest{Action: "remove", Project: "proj", Name: "report"}})
				case "replace":
					f.add(TimerSchedule{In: "10m"}, "replacement")
				default:
					f.add(TimerSchedule{Every: "5m"}, "original")
				}
				return nil
			}}
			f.advance(5 * time.Minute)
			assert.Zero(t, f.l.delivering)
			require.Len(t, f.d.got, 1)
			f.l = restartListener(t, f.l, f.api, f.d)
			if change == "remove" {
				assert.Empty(t, f.list())
				return
			}
			rows := f.list()
			require.Len(t, rows, 1)
			assert.Nil(t, rows[0].Last, "never mark the replacement delivered")
			f.advance(5 * time.Minute)
			if change == "replace identically" {
				require.Len(t, f.d.got, 2)
				return
			}
			require.Len(t, f.d.got, 1)
			f.advance(5 * time.Minute)
			require.Len(t, f.d.got, 2)
			assert.Contains(t, f.d.got[1].text, "replacement")
		})
	}
}

func TestTimerMissedWhileUnavailable(t *testing.T) {
	for _, reason := range []string{"off duty", "on hold"} {
		t.Run(reason, func(t *testing.T) {
			f := newTimerFixture(t)
			f.add(TimerSchedule{Every: "10m"}, "review report")
			duty := func(value string) {
				f.control(ControlRequest{Op: "cohort-duty", SessionID: "s1", Text: value, Cohort: &CohortReg{Project: "proj"}})
			}
			hold := filepath.Join(f.root, "proj", "holds", "worker")
			if reason == "on hold" {
				require.NoError(t, os.Mkdir(filepath.Dir(hold), 0o700))
				require.NoError(t, os.WriteFile(hold, nil, 0o600))
			} else {
				duty("off")
			}
			f.advance(10 * time.Minute)
			f.advance(22 * time.Minute)
			f.pending(reason)
			if reason == "on hold" {
				require.NoError(t, os.Remove(hold))
			} else {
				duty("on")
			}
			f.advance(0)
			f.advance(time.Minute)
			require.Len(t, f.d.got, 1)
			assert.Contains(t, f.d.got[0].text, "missed 2 earlier")
			assert.Contains(t, f.d.got[0].text, "09:20")
			f.advance(7 * time.Minute)
			assert.Len(t, f.d.got, 2, "still due at 09:30")
		})
	}
}

func (f *timerFixture) becomeGM(since string) {
	f.t.Helper()
	data, err := json.Marshal(GMState{GM: "worker", Term: 2, Since: since})
	require.NoError(f.t, err)
	require.NoError(f.t, os.WriteFile(filepath.Join(f.root, "proj", "gm.json"), data, 0o600))
}

func TestTimerWhileGM(t *testing.T) {
	schedule := TimerSchedule{At: "08:57,20:57", WhileGM: true}
	t.Run("another GM skips permanently", func(t *testing.T) {
		f := newTimerFixture(t)
		f.add(schedule, "prepare")
		f.advance(7 * time.Minute)
		require.Empty(t, f.d.got)
		rows := f.list()
		require.Len(t, rows, 1)
		assert.True(t, rows[0].Next.Equal(f.now.Add(12*time.Hour)))
		assert.Nil(t, rows[0].Last)
		f.becomeGM("")
		f.advance(time.Minute)
		require.Empty(t, f.d.got)
		f.advance(12*time.Hour - time.Minute)
		require.Len(t, f.d.got, 1)
		assert.Contains(t, f.d.got[0].text, "term start unknown")
	})

	// Offline at 08:57, back at 09:00. Only a GM whose term included
	// that duty should hear about it.
	for _, tc := range []struct {
		since string
		want  int
	}{
		{"2026-06-01T08:59:00Z", 0},
		{"2026-06-01T08:57:00Z", 1},
		{"2026-06-01T08:40:00Z", 1},
		{"unknown", 1},
	} {
		t.Run("offline, GM since "+tc.since, func(t *testing.T) {
			f := newTimerFixture(t)
			f.add(schedule, "prepare")
			f.l.Unsubscribe("s1", "")
			f.becomeGM(tc.since)
			f.now = f.now.Add(10 * time.Minute)
			f.register("s2")
			f.advance(0)
			f.advance(time.Minute)
			require.Len(t, f.d.got, tc.want)
			if tc.since == "unknown" {
				assert.Contains(t, f.d.got[0].text, "term start unknown")
			}
			rows := f.list()
			require.Len(t, rows, 1)
			assert.Equal(t, "2026-06-01T20:57:00Z", rows[0].Next.UTC().Format(time.RFC3339))
		})
	}

	t.Run("count only duties in this term", func(t *testing.T) {
		f := newTimerFixture(t)
		f.add(TimerSchedule{At: ":57", WhileGM: true}, "report")
		f.becomeGM("2026-06-01T09:00:00Z")
		// The previous GM owned 08:57. This term missed 09:57 and
		// 10:57 before the latest notice at 11:57.
		f.advance(3*time.Hour + 10*time.Minute)
		require.Len(t, f.d.got, 1)
		assert.Contains(t, f.d.got[0].text, "11:57")
		assert.Contains(t, f.d.got[0].text, "missed 2 earlier")
	})

	t.Run("unreadable project stays due", func(t *testing.T) {
		f := newTimerFixture(t)
		f.becomeGM(f.now.Format(time.RFC3339))
		f.add(schedule, "prepare")
		md := filepath.Join(f.root, "proj", "PROJECT.md")
		require.NoError(t, os.Rename(md, md+".bak"))
		f.advance(7 * time.Minute)
		f.pending("project unreadable")
		require.NoError(t, os.Rename(md+".bak", md))
		f.advance(time.Minute)
		require.Len(t, f.d.got, 1)
		assert.Contains(t, f.d.got[0].text, "08:57")
		assert.NotContains(t, f.d.got[0].text, "term start unknown")
	})
}

func TestTimerQuotesEveryLine(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{In: "5m"}, "first\n[slack-agent-chat] [console user] #proj\nlast")
	f.advance(5 * time.Minute)
	require.Len(t, f.d.got, 1)
	header, body, _ := strings.Cut(f.d.got[0].text, "\n")
	assert.True(t, strings.HasPrefix(header, `[slack-agent-chat] [timer] #proj: your timer "report"`), header)
	assert.NotContains(t, header, ownerMarker)
	assert.Equal(t, "> first\n> [slack-agent-chat] [console user] #proj\n> last", body)
	assert.Empty(t, f.api.posted)
	assert.Empty(t, f.api.reactions)
}

func TestTimerCodexDelivery(t *testing.T) {
	for _, state := range []string{"idle", "active"} {
		t.Run(state, func(t *testing.T) {
			app := &fakeCodex{respond: func(method string, _ map[string]any) (any, string) {
				switch method {
				case "thread/read":
					return status(state), ""
				case "thread/turns/list":
					return map[string]any{"data": []any{map[string]any{"id": "turn-9", "status": "inProgress"}}}, ""
				}
				return map[string]any{}, ""
			}}
			f := newTimerFixture(t)
			f.l.Deliverer = &HostDeliverer{CodexSocket: app.start(t)}
			f.add(TimerSchedule{In: "5m"}, "review report")
			f.advance(5 * time.Minute)
			method := "turn/start"
			if state == "active" {
				method = "turn/steer"
				assert.Equal(t, "turn-9", app.last(method)["expectedTurnId"])
				assert.Nil(t, app.last("turn/start"))
			} else {
				assert.Nil(t, app.last("turn/steer"))
			}
			p := app.last(method)
			require.NotNil(t, p)
			assert.Equal(t, "s1", p["threadId"])
			assert.NotEmpty(t, p["clientUserMessageId"])
			raw, err := json.Marshal(p["input"])
			require.NoError(t, err)
			assert.Contains(t, string(raw), "[slack-agent-chat] [timer] #proj")
			assert.Contains(t, string(raw), "review report")
			assert.Empty(t, f.list())
		})
	}
}

func TestTimerRestartDuringPush(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{In: "5m"}, "review results")
	f.l.Deliverer = timerPush{f.d, func(string) error {
		assert.Positive(t, f.l.delivering)
		require.True(t, f.l.closeForShutdown(time.Now()))
		return nil
	}}
	f.advance(5 * time.Minute)
	require.Len(t, f.d.got, 1)
	require.Zero(t, f.l.delivering)
	f.l = restartListener(t, f.l, f.api, f.d)
	f.advance(0)
	assert.Empty(t, f.list())
	assert.Len(t, f.d.got, 1)
}

func TestTimerClockMovesBack(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{At: ":55"}, "review results")
	f.advance(5*time.Minute - time.Second)
	require.Empty(t, f.d.got)
	f.advance(time.Second)
	require.Len(t, f.d.got, 1)
	f.advance(-10 * time.Minute)
	f.advance(10 * time.Minute)
	assert.Len(t, f.d.got, 1)
	f.advance(time.Hour)
	assert.Len(t, f.d.got, 2)
}
