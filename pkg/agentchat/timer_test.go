package agentchat

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestTimerFile(t *testing.T) {
	f := newTimerFixture(t)
	request := TimerRequest{Action: "add", Project: "proj", Text: strings.Repeat("⏰", 2000), Schedule: TimerSchedule{In: "10m"}}
	req := ControlRequest{Op: "timer", SessionID: "s1", Timer: &request}
	for i := range 50 {
		request.Name = fmt.Sprintf("timer-%02d", i)
		f.control(req)
	}
	path := timerPath(f.l.StateFile)
	st, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0600), st.Mode().Perm())
	before, err := os.ReadFile(path)
	require.NoError(t, err)
	request.Name = "extra"
	assert.False(t, f.l.Control(t.Context(), req).OK)
	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, before, after)
	request.Name = "timer-00"
	request.Text = "new"
	f.control(req)
	rows := f.list()
	require.Len(t, rows, 50)
	assert.Equal(t, "new", rows[0].Text)
	f.l.Unsubscribe("s1", "")
	request.Action = "remove"
	request.Text = ""
	request.Schedule = TimerSchedule{}
	assert.False(t, f.l.Control(t.Context(), req).OK)
	assert.Len(t, f.list(), 50)
}

func TestTimerBadFileDoesNotStopListener(t *testing.T) {
	f := newTimerFixture(t)
	path := timerPath(f.l.StateFile)
	for _, raw := range []string{"{", "null", `{"proj/name":{}}`} {
		require.NoError(t, os.WriteFile(path, []byte(raw), 0600))
		f.l = restartListener(t, f.l, f.api, f.d)
		core, logs := observer.New(zap.ErrorLevel)
		f.l.Log = zap.New(core)
		f.advance(0)
		require.Positive(t, logs.Len())
		for _, req := range []TimerRequest{
			{Action: "list"},
			{Action: "add", Project: "proj", Name: "name", Text: "text", Schedule: TimerSchedule{In: "1h"}},
			{Action: "remove", Project: "proj", Name: "name"},
		} {
			resp := f.l.Control(t.Context(), ControlRequest{Op: "timer", SessionID: "s1", Timer: &req})
			assert.False(t, resp.OK)
			assert.Contains(t, resp.Error, "timers.json")
		}
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, raw, string(data))
	}
	f.l.HandleMessage(t.Context(), Message{Channel: "C1", TS: "2000.5", User: "UBR", Text: "hello"})
	f.now = f.now.Add(checkpointInterval)
	f.l.CohortTick(t.Context())
	require.Len(t, f.d.got, 2)
	assert.Contains(t, f.d.got[0].text, "hello")
	assert.Contains(t, f.d.got[1].text, "checkpoint")
}

func TestTimerSaveFailure(t *testing.T) {
	f := newTimerFixture(t)
	// Force CreateTemp to fail even as root.
	f.l.StateFile = filepath.Join(t.TempDir(), "missing", "state.json")
	resp := f.l.Control(t.Context(), ControlRequest{Op: "timer", SessionID: "s1", Timer: &TimerRequest{
		Action: "add", Project: "proj", Name: "test", Text: "check", Schedule: TimerSchedule{In: "5m"},
	}})
	require.False(t, resp.OK)
	assert.Contains(t, resp.Error, "saving timers")
	assert.Empty(t, f.list())
}

func TestTimerMarkRetry(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{In: "10m"}, "check results")
	path := timerPath(f.l.StateFile)
	f.l.Deliverer = timerPush{f.d, func(string) error {
		// Disk becomes unavailable between sending and recording success.
		require.NoError(t, os.Rename(path, path+".saved"))
		require.NoError(t, os.Mkdir(path, 0700))
		return nil
	}}
	f.advance(10 * time.Minute)
	require.Len(t, f.d.got, 1)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Rename(path+".saved", path))
	f.advance(time.Minute)
	assert.Len(t, f.d.got, 1)
	assert.Empty(t, f.list())
}

func TestTimerConcurrentTicks(t *testing.T) {
	f := newTimerFixture(t)
	f.add(TimerSchedule{Every: "10m"}, "check results")
	f.now = f.now.Add(10 * time.Minute)
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.l.timerTick(t.Context())
	}()
	f.l.timerTick(t.Context())
	<-done
	require.Len(t, f.d.got, 1)
	rows := f.list()
	require.Len(t, rows, 1)
	assert.True(t, rows[0].Last.Equal(f.now))
	assert.True(t, rows[0].Next.Equal(f.now.Add(10*time.Minute)))
}
