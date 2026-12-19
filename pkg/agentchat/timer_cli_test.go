package agentchat

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Exercise the real CLI, socket, timer storage and listener using a temporary
// home. The socket is local and the fixture provides a fake clock and Slack.
func timerCLI(t *testing.T, session string) (*timerFixture, func(), func(...string) (int, string, string)) {
	t.Helper()
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	t.Setenv("CODEX_THREAD_ID", session)
	f := newTimerFixture(t)
	h := testHome(t)
	require.NoError(t, os.WriteFile(h.EnvFile, nil, 0o600))
	f.l.StateFile = h.StateFile
	stop := fakeListener(t, h, f.l.Control)
	return f, stop, func(args ...string) (int, string, string) {
		var out, errs strings.Builder
		code := RunCLI(append([]string{"--env-file", h.EnvFile}, args...), strings.NewReader(""), &out, &errs)
		return code, out.String(), errs.String()
	}
}

func TestTimerCLI(t *testing.T) {
	f, stop, run := timerCLI(t, "s1")
	ok := func(args ...string) string {
		t.Helper()
		code, out, errs := run(args...)
		require.Zero(t, code, errs)
		require.Empty(t, errs)
		return out
	}
	assert.Contains(t, ok("capabilities"), "timers-v1")
	assert.Contains(t, ok("help"), "timer add")
	text := "review\nnext\tsteps"
	out := ok("timer", "add", "review", "--project", "proj", "--text", text, "--every", "1h")
	var reply struct{ Timers []TimerStatus }
	require.NoError(t, json.Unmarshal([]byte(out), &reply))
	require.Len(t, reply.Timers, 1)
	item := reply.Timers[0]
	assert.Equal(t, "review", item.Name)
	assert.Equal(t, "proj", item.Project)
	assert.Equal(t, text, item.Text)
	assert.Equal(t, "1h", item.Schedule.Every)
	assert.True(t, item.Next.Equal(f.now.Add(time.Hour)))
	assert.Nil(t, item.Last)
	assert.JSONEq(t, out, ok("timer", "list", "--format", "json"))
	assert.JSONEq(t, `{"ok":true,"timers":[]}`, ok("timer", "list", "--project", "other"))

	f.advance(time.Hour)
	table := ok("timer", "list", "--project", "proj", "--format", "table")
	for _, part := range []string{"proj", "review", "1h", f.now.Local().Format(time.RFC3339), `"review\nnext\tsteps"`} {
		assert.Contains(t, table, part)
	}
	ok("timer", "remove", "review", "--project", "proj")
	assert.JSONEq(t, `{"ok":true,"timers":[]}`, ok("timer", "list"))

	// Interpret --on using the listener's clock, even when the caller's
	// local time differs from it.
	when := f.now.Add(time.Hour).Format(timerDateTime)
	ok("timer", "add", "review", "--project", "proj", "--text", "check", "--on", when)
	ok("timer", "remove", "review", "--project", "proj")

	ok("timer", "add", "daily", "--project", "proj", "--text", "check", "--at", "09:00,21:00", "--days", "mon,tue", "--while-gm")
	t.Setenv("CODEX_THREAD_ID", "")
	online := ok("timer", "list")
	reply.Timers = nil
	require.NoError(t, json.Unmarshal([]byte(online), &reply))
	require.Len(t, reply.Timers, 1)
	assert.Equal(t, TimerSchedule{At: "09:00,21:00", Days: "mon,tue", WhileGM: true}, reply.Timers[0].Schedule)
	stop()
	assert.Contains(t, ok("timer", "list", "--format", "table"), "daily")

	// A stopped listener cannot report a broken file, so the CLI must.
	file := timerPath(f.l.StateFile)
	require.NoError(t, os.WriteFile(file, []byte("{"), 0o600))
	code, out, errs := run("timer", "list")
	assert.NotZero(t, code)
	assert.Empty(t, out)
	assert.Contains(t, errs, "timers.json")
	data, err := os.ReadFile(file)
	require.NoError(t, err)
	assert.Equal(t, "{", string(data))
}

func TestTimerCLIRequiresRegistrationForWrites(t *testing.T) {
	_, _, run := timerCLI(t, "")
	for _, session := range []string{"", "unregistered"} {
		t.Setenv("CODEX_THREAD_ID", session)
		for _, args := range [][]string{
			{"timer", "add", "a", "--project", "proj", "--text", "test", "--in", "5m"},
			{"timer", "remove", "a", "--project", "proj"},
		} {
			code, out, errs := run(args...)
			assert.NotZero(t, code, args)
			assert.Empty(t, out)
			assert.NotEmpty(t, errs)
		}
	}
}

func TestTimerCLIRejectsInvalidInput(t *testing.T) {
	_, _, run := timerCLI(t, "s1")
	cases := [][]string{
		{}, {"unknown"}, {"list", "name"}, {"list", "--format", "csv"}, {"list", "--project="},
		{"list", "--text", "a"}, {"remove"}, {"remove", "one", "two", "--project", "proj"},
		{"remove", "a", "--project", "proj", "--in", "1h"}, {"remove", "a"},
		{"add", "a", "--text", "a", "--in", "30m"},
		{"add", "a", "--project", "proj", "--in", "30m"},
		{"add", "--project", "proj", "--in", "30m", "--text", "a"},
		{"add", "A", "--project", "proj", "--in", "30m", "--text", "a"},
		{"add", "a", "--project", "proj", "--in", "30m", "--text", strings.Repeat("⌚", 2001)},
	}
	for _, flags := range [][]string{
		{}, {"--unknown"}, {"--format", "table"}, {"--every", "1h", "--in", "1h"},
		{"--every", "30m", "--every", "1h"}, {"--in=", "--at", ":45"},
		{"--every", "1m"}, {"--on", "2001-01-01 12:00"}, {"--every", "1h", "--while-gm"},
		{"--at", ":43", "--while-gm", "--while-gm=false"},
		{"--at", "25:00"}, {"--at", ":60"}, {"--in", "1h", "--days", "mon"},
	} {
		cases = append(cases, append([]string{"add", "a", "--project", "proj", "--text", "check"}, flags...))
	}
	for _, args := range cases {
		code, out, errs := run(append([]string{"timer"}, args...)...)
		assert.NotZero(t, code, args)
		assert.Empty(t, out, args)
		assert.NotEmpty(t, errs, args)
	}
	code, out, errs := run("timer", "list")
	require.Zero(t, code, errs)
	assert.JSONEq(t, `{"ok":true,"timers":[]}`, out)
}
