package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetectSessionAgy(t *testing.T) {
	env := map[string]string{
		"ANTIGRAVITY_CONVERSATION_ID": "conv", "ANTIGRAVITY_LS_ADDRESS": "localhost:4242",
		"ANTIGRAVITY_CSRF_TOKEN": "tok", "ANTIGRAVITY_AGENTAPI_EXE": "/bin/agy",
		"ANTIGRAVITY_SOURCE_METADATA": `{"conversationId":"conv","rootConversationId":"conv"}`,
		"CLAUDE_CODE_SESSION_ID":      "inherited", // agy started from a Claude Code terminal
	}
	sub, err := detectSession(envMap(env))
	require.NoError(t, err)
	assert.Equal(t, &Subscription{SessionID: "conv", Kind: KindAgy, Socket: "localhost:4242", Token: "tok", Exe: "/bin/agy"}, sub)

	env["ANTIGRAVITY_SOURCE_METADATA"] = `{"conversationId":"conv","rootConversationId":"parent"}`
	_, err = detectSession(envMap(env))
	assert.ErrorContains(t, err, "subagent")

	_, err = detectSession(envMap(map[string]string{"ANTIGRAVITY_CONVERSATION_ID": "conv"}))
	assert.ErrorContains(t, err, "ANTIGRAVITY_LS_ADDRESS")
}

func TestValidateAgySubscription(t *testing.T) {
	ok := &Subscription{SessionID: "c", Kind: KindAgy, Socket: "localhost:1", Token: "t", Channels: []string{"C1"}}
	assert.NoError(t, validateSubscription(ok))
	bad := *ok
	bad.Token = ""
	assert.Error(t, validateSubscription(&bad))
}

func TestSplitNotice(t *testing.T) {
	assert.Equal(t, []string{"short"}, splitNotice("short", 10))
	assert.Equal(t, []string{"aaa\nbbb\n", "ccc"}, splitNotice("aaa\nbbb\nccc", 9))
	parts := splitNotice(strings.Repeat("é", 10), 5) // 2-byte runes, no line breaks
	for _, p := range parts {
		assert.LessOrEqual(t, len(p), 5)
		assert.True(t, strings.HasPrefix(p, "é"), "never split inside a rune: %q", p)
	}
	assert.Equal(t, strings.Repeat("é", 10), strings.Join(parts, ""))
}

// fakeAgy writes an agy stand-in that logs each agentapi call (arguments
// ending in |, then the server variables and a record separator) and
// answers with out and code.
func fakeAgy(t *testing.T, out string, code int) (exe, log string) {
	dir := t.TempDir()
	log = filepath.Join(dir, "calls")
	exe = filepath.Join(dir, "agy")
	script := "#!/bin/sh\n" +
		`printf '%s|' "$@" >> ` + log + "\n" +
		`printf '%s %s\036' "$ANTIGRAVITY_LS_ADDRESS" "$ANTIGRAVITY_CSRF_TOKEN" >> ` + log + "\n" +
		"cat <<'JSON'\n" + out + "\nJSON\n" +
		"exit " + string(rune('0'+code)) + "\n"
	require.NoError(t, os.WriteFile(exe, []byte(script), 0o755))
	return exe, log
}

func TestDeliverAgy(t *testing.T) {
	exe, log := fakeAgy(t, `{"response":{}}`, 0)
	t.Setenv("ANTIGRAVITY_CSRF_TOKEN", "inherited") // never passed on
	sub := &Subscription{SessionID: "conv", Kind: KindAgy, Socket: "localhost:4242", Token: "tok", Exe: exe}
	text := "[slack-agent-chat] header\n" + strings.Repeat("line\n", agyMaxPart/5+10)
	require.NoError(t, DeliverAgy(context.Background(), sub, text))
	data, err := os.ReadFile(log)
	require.NoError(t, err)
	calls := strings.Split(strings.TrimSuffix(string(data), "\x1e"), "\x1e")
	require.Len(t, calls, 2, "two parts")
	assert.True(t, strings.HasPrefix(calls[0], "agentapi|send-message|conv|[slack-agent-chat] header"))
	assert.True(t, strings.HasSuffix(calls[0], "localhost:4242 tok"))
	assert.Contains(t, calls[1], "|conv|[slack-agent-chat] (continued, part 2 of 2)\nline")
}

func TestDeliverAgyGone(t *testing.T) {
	for _, msg := range []string{
		`rpc error: code = Unavailable desc = connection error: desc = \"transport: Error while dialing: dial tcp [::1]:4242: connect: connection refused\"`,
		`rpc error: code = Unauthenticated desc = unauthenticated: invalid CSRF token`,
	} {
		exe, _ := fakeAgy(t, `{"response":{},"error":"`+msg+`"}`, 1)
		sub := &Subscription{SessionID: "conv", Kind: KindAgy, Socket: "localhost:4242", Token: "tok", Exe: exe}
		err := DeliverAgy(context.Background(), sub, "hi")
		assert.True(t, errors.Is(err, ErrSessionGone), "%v", err)
	}
	exe, _ := fakeAgy(t, `{"response":{},"error":"rpc error: code = Internal desc = boom"}`, 1)
	sub := &Subscription{SessionID: "conv", Kind: KindAgy, Socket: "localhost:4242", Token: "tok", Exe: exe}
	err := DeliverAgy(context.Background(), sub, "hi")
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrSessionGone))
	assert.Contains(t, err.Error(), "boom")
}

func TestAgySessionAliveWithoutServer(t *testing.T) {
	alive, err := AgySessionAlive(context.Background(), &Subscription{SessionID: "c", Socket: "127.0.0.1:1", Token: "t"})
	assert.NoError(t, err)
	assert.False(t, alive)
}

// writeTranscript writes steps as an agy transcript.jsonl.
func writeTranscript(t *testing.T, steps ...map[string]any) string {
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	var b bytes.Buffer
	for i, s := range steps {
		s["step_index"] = i
		data, err := json.Marshal(s)
		require.NoError(t, err)
		b.Write(append(data, '\n'))
	}
	require.NoError(t, os.WriteFile(path, b.Bytes(), 0o600))
	return path
}

func userInput(prompt string) map[string]any {
	return map[string]any{"source": "USER_EXPLICIT", "type": "USER_INPUT",
		"content": "<USER_REQUEST>\n" + prompt + "\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: now.\n</ADDITIONAL_METADATA>"}
}

func notice(text string) map[string]any {
	return map[string]any{"source": "SYSTEM", "type": "SYSTEM_MESSAGE", "content": "<SYSTEM_MESSAGE>\n" + text + "\n</SYSTEM_MESSAGE>"}
}

func response(text string, tools bool) map[string]any {
	s := map[string]any{"source": "MODEL", "type": "PLANNER_RESPONSE", "content": text}
	if tools {
		s["tool_calls"] = []any{map[string]any{"name": "run_command"}}
	}
	return s
}

func TestAgyNewPrompt(t *testing.T) {
	assert.True(t, agyNewPrompt(filepath.Join(t.TempDir(), "none.jsonl"), "%agents: hi"), "first turn: no transcript yet")
	tr := writeTranscript(t, userInput("fix it"), response("done", false))
	assert.True(t, agyNewPrompt(tr, "%agents: hi"), "a new prompt")
	tr = writeTranscript(t, userInput("%agents: hi"), response("ok", false), notice("[slack-agent-chat] x"), response("ok", false))
	assert.False(t, agyNewPrompt(tr, "%agents: hi"), "a notice's turn still reports the old prompt")
}

func TestAgyTerminalTurn(t *testing.T) {
	tr := writeTranscript(t, userInput("fix it"), response("", true), map[string]any{"type": "GENERIC", "content": "ran"}, response("Fixed.", false))
	got, ok := agyTerminalTurn(tr)
	assert.True(t, ok)
	assert.Equal(t, "Fixed.", got)

	tr = writeTranscript(t, userInput("fix it"), response("Fixed.", false), notice("[slack-agent-chat] hi"), response("", true), response("Answered.", false))
	_, ok = agyTerminalTurn(tr)
	assert.False(t, ok, "a turn a notice started")

	tr = writeTranscript(t, notice("[slack-agent-chat] hi"), response("", true), userInput("also this"), response("Both done.", false))
	got, ok = agyTerminalTurn(tr)
	assert.True(t, ok, "the user typed during the turn")
	assert.Equal(t, "Both done.", got)

	tr = writeTranscript(t, userInput("fix it"), response("Long "+strings.Repeat("x", 10)+"\n<truncated 99 bytes>\n\nNOTE: The output was truncated.", false))
	got, ok = agyTerminalTurn(tr)
	assert.True(t, ok)
	assert.Equal(t, "Long xxxxxxxxxx\n\n_(the rest was cut off in agy's transcript)_", got)

	_, ok = agyTerminalTurn(filepath.Join(t.TempDir(), "none.jsonl"))
	assert.False(t, ok)
}

func TestAgyQuestions(t *testing.T) {
	in := `{"questions":[{"question":"Which?","is_multi_select":true,"options":["a",{"label":"b","description":"bee"},{"text":"c"}]}]}`
	msg, ok := FormatQuestions("U1", "bot", agyQuestions(json.RawMessage(in)))
	require.True(t, ok)
	assert.Contains(t, msg, "*1.* Which? _(pick any)_")
	assert.Contains(t, msg, "a) a\n")
	assert.Contains(t, msg, "b) b — bee\n")
	assert.Contains(t, msg, "c) c\n")
	_, ok = FormatQuestions("U1", "bot", agyQuestions(json.RawMessage(`{}`)))
	assert.False(t, ok)
}

func runAgyHookJSON(t *testing.T, hook, envFile string, ev map[string]any) map[string]any {
	in, err := json.Marshal(ev)
	require.NoError(t, err)
	var out, errOut bytes.Buffer
	code := RunCLI([]string{"--env-file", envFile, hook}, bytes.NewReader(in), &out, &errOut)
	assert.Equal(t, 0, code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &got), "stdout %q", out.String())
	return got
}

func TestAgyHooksDoNothingWithoutCause(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "slack-mcp-server.env") // never read
	tr := writeTranscript(t, userInput("fix it"), response("Fixed.", false))
	base := func(extra map[string]any) map[string]any {
		ev := map[string]any{"conversationId": "c", "rootConversationId": "c", "transcriptPath": tr}
		for k, v := range extra {
			ev[k] = v
		}
		return ev
	}
	assert.Empty(t, runAgyHookJSON(t, "agy-relay-hook", missing, base(map[string]any{"invocationNum": 1, "lastUserInput": "%agents: hi"})), "not a turn's first call")
	assert.Empty(t, runAgyHookJSON(t, "agy-relay-hook", missing, base(map[string]any{"invocationNum": 0, "lastUserInput": "fix it"})), "not a relay")
	assert.Empty(t, runAgyHookJSON(t, "agy-relay-hook", missing, map[string]any{"conversationId": "sub", "rootConversationId": "c", "invocationNum": 0, "lastUserInput": "%agents: hi"}), "a subagent")
	assert.Empty(t, runAgyHookJSON(t, "agy-ask-hook", missing, base(map[string]any{"toolCall": map[string]any{"name": "ask_question", "args": map[string]any{}}})))
	notice := writeTranscript(t, notice("[slack-agent-chat] hi"), response("ok", false))
	assert.Empty(t, runAgyHookJSON(t, "agy-stop-hook", missing, map[string]any{"conversationId": "c", "transcriptPath": notice}), "a notice's turn")
}

func TestAgyRelayHookBlocksTurnOnFailure(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "slack-mcp-server.env")
	tr := writeTranscript(t, userInput("fix it"), response("Fixed.", false))
	got := runAgyHookJSON(t, "agy-relay-hook", missing, map[string]any{
		"conversationId": "c", "transcriptPath": tr, "invocationNum": 0, "lastUserInput": "%agents: hi",
	})
	assert.Equal(t, "terminate", got["terminationBehavior"])
	steps, _ := got["injectSteps"].([]any)
	require.Len(t, steps, 1)
	assert.Contains(t, steps[0].(map[string]any)["errorMessage"].(map[string]any)["userMessage"], "slack-agent-chat relay:")
}
