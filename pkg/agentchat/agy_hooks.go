package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"github.com/slack-go/slack"
)

// agy's hooks (in ~/.gemini/config/hooks.json) take and return their own
// JSON, so they get their own commands:
//
//   - agy-relay-hook (PreInvocation): agy has no prompt-submit hook, so the
//     %agents relay runs before the first model call of each turn, when the
//     turn's prompt is new. The relay's note for the agent, or the reason it
//     failed (which stops the turn), is injected into the conversation.
//   - agy-ask-hook (PreToolUse on ask_question): posts the questions to the
//     direct channel and denies the terminal question, like ask-hook.
//   - agy-stop-hook (Stop): DMs the owner the final response of a turn they
//     typed at the terminal, read from the conversation's transcript.
//
// Every one prints a JSON object, even when it does nothing, and exits 0, so
// it can never block agy.

// agyHookEvent is the part of an agy hook event the Slack hooks read.
type agyHookEvent struct {
	ConversationID     string `json:"conversationId"`
	RootConversationID string `json:"rootConversationId"`
	Cwd                string `json:"cwd"`
	TranscriptPath     string `json:"transcriptPath"`
	LastUserInput      string `json:"lastUserInput"`
	InvocationNum      *int   `json:"invocationNum"`     // PreInvocation
	TerminationReason  string `json:"terminationReason"` // Stop
	ToolCall           struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"toolCall"` // PreToolUse
}

// subagent reports whether the event comes from a subagent's conversation,
// which never watches Slack.
func (ev agyHookEvent) subagent() bool {
	return ev.RootConversationID != "" && ev.RootConversationID != ev.ConversationID
}

func isAgyHook(cmd string) bool {
	return cmd == "agy-relay-hook" || cmd == "agy-ask-hook" || cmd == "agy-stop-hook"
}

// runAgyHook runs one agy hook. Cheap checks come first: PreInvocation runs
// before every model call.
func runAgyHook(name, envFile string, stdin io.Reader, stdout, stderr io.Writer) int {
	out := map[string]any{}
	defer func() {
		data, _ := json.Marshal(out)
		fmt.Fprintln(stdout, string(data))
	}()
	var ev agyHookEvent
	if json.NewDecoder(stdin).Decode(&ev) != nil || ev.subagent() {
		return 0
	}
	var response string
	switch name {
	case "agy-relay-hook":
		if ev.InvocationNum == nil || *ev.InvocationNum != 0 {
			return 0
		}
		if _, _, ok := ParseRelayPrompt(ev.LastUserInput); !ok || !agyNewPrompt(ev.TranscriptPath, ev.LastUserInput) {
			return 0
		}
	case "agy-stop-hook":
		var ok bool
		if response, ok = agyTerminalTurn(ev.TranscriptPath); !ok {
			return 0
		}
	}
	path, err := ResolveEnvFile(envFile, os.Getenv)
	if err == nil {
		err = LoadEnvFile(path)
	}
	if err != nil {
		if name == "agy-relay-hook" {
			blockAgyTurn(out, err)
		} else {
			fmt.Fprintf(stderr, "slack-agent-chat: %v\n", err)
		}
		return 0
	}
	c := &cli{home: NewHome(path), stdin: stdin, stdout: stdout, stderr: stderr,
		bot: slack.New(os.Getenv("SLACK_MCP_XOXB_TOKEN")), user: slack.New(os.Getenv("SLACK_MCP_XOXP_TOKEN"))}
	ctx, cancel := context.WithTimeout(context.Background(), relayTimeout)
	defer cancel()
	switch name {
	case "agy-relay-hook":
		channelName, ts, err := c.postRelay(ctx, ev.ConversationID, ev.LastUserInput)
		if err != nil {
			blockAgyTurn(out, err)
			return 0
		}
		out["injectSteps"] = []any{map[string]any{"systemMessage": map[string]string{"systemMessage": relayContext(channelName, ts)}}}
	case "agy-ask-hook":
		posted := c.postQuestions(ctx, ev.ConversationID, agyQuestions(ev.ToolCall.Args))
		if len(posted) > 0 {
			out["decision"], out["reason"] = "deny", askHookReason(posted)
		}
	case "agy-stop-hook":
		c.sendTurnDM(ctx, ev.Cwd, response)
	}
	return 0
}

// blockAgyTurn stops a %agents turn before the model runs, showing the
// owner why the relay failed.
func blockAgyTurn(out map[string]any, err error) {
	out["injectSteps"] = []any{map[string]any{"errorMessage": map[string]string{"userMessage": "slack-agent-chat relay: " + err.Error()}}}
	out["terminationBehavior"] = "terminate"
}

// agyStep is one step of an agy transcript.jsonl.
type agyStep struct {
	Type      string            `json:"type"` // USER_INPUT, PLANNER_RESPONSE, SYSTEM_MESSAGE, …
	Content   string            `json:"content"`
	ToolCalls []json.RawMessage `json:"tool_calls"`
}

// final reports whether the step is a model response that ends a turn.
func (s agyStep) final() bool { return s.Type == "PLANNER_RESPONSE" && len(s.ToolCalls) == 0 }

// readAgyTranscript reads the steps of a transcript.jsonl.
func readAgyTranscript(path string) ([]agyStep, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var steps []agyStep
	dec := json.NewDecoder(f)
	for {
		var s agyStep
		if err := dec.Decode(&s); err != nil {
			if errors.Is(err, io.EOF) {
				return steps, nil
			}
			return steps, err
		}
		steps = append(steps, s)
	}
}

// userRequest is the prompt inside a USER_INPUT step's <USER_REQUEST> tags.
func userRequest(content string) string {
	const open, closing = "<USER_REQUEST>", "</USER_REQUEST>"
	if i := strings.Index(content, open); i >= 0 {
		if j := strings.Index(content[i:], closing); j >= 0 {
			return strings.TrimSpace(content[i+len(open) : i+j])
		}
	}
	return strings.TrimSpace(content)
}

// agyNewPrompt reports whether the turn starting now began with prompt typed
// at the terminal. When PreInvocation runs, the transcript does not yet hold
// the step that started the turn, and lastUserInput is the latest prompt
// ever typed: so the prompt is new unless the transcript's latest prompt is
// the same one, as it is in a turn a Slack notice started. (Typing the same
// prompt twice in a row looks like a notice turn.)
func agyNewPrompt(transcript, prompt string) bool {
	steps, err := readAgyTranscript(transcript)
	if errors.Is(err, os.ErrNotExist) {
		return true // the conversation's first turn
	}
	if err != nil && len(steps) == 0 {
		return false
	}
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].Type == "USER_INPUT" {
			return userRequest(steps[i].Content) != strings.TrimSpace(prompt)
		}
	}
	return true
}

// truncatedRe matches the note agy's transcript puts in place of the end
// of a long step.
var truncatedRe = regexp.MustCompile(`(?s)\n<truncated \d+ bytes>\n.*$`)

// agyTerminalTurn returns the final response of the turn that just ended,
// if the owner typed a prompt at the terminal during it. A turn runs from
// the step after the previous turn's final response.
func agyTerminalTurn(transcript string) (string, bool) {
	steps, _ := readAgyTranscript(transcript)
	last := len(steps) - 1
	for last >= 0 && steps[last].Type != "PLANNER_RESPONSE" {
		last--
	}
	if last < 0 || !steps[last].final() || strings.TrimSpace(steps[last].Content) == "" {
		return "", false
	}
	for i := last - 1; i >= 0 && !steps[i].final(); i-- {
		if steps[i].Type == "USER_INPUT" {
			text := steps[last].Content
			if truncatedRe.MatchString(text) {
				text = truncatedRe.ReplaceAllString(text, "\n\n_(the rest was cut off in agy's transcript)_")
			}
			return text, true
		}
	}
	return "", false
}

// agyQuestions converts ask_question arguments to AskUserQuestion's shape,
// which FormatQuestions renders. Options may be strings or objects.
func agyQuestions(args json.RawMessage) json.RawMessage {
	var in struct {
		Questions []struct {
			Question      string            `json:"question"`
			Header        string            `json:"header"`
			IsMultiSelect bool              `json:"is_multi_select"`
			Options       []json.RawMessage `json:"options"`
		} `json:"questions"`
	}
	if json.Unmarshal(args, &in) != nil {
		return nil
	}
	type option struct {
		Label       string `json:"label"`
		Description string `json:"description,omitempty"`
	}
	type question struct {
		Question    string   `json:"question"`
		Header      string   `json:"header,omitempty"`
		MultiSelect bool     `json:"multiSelect"`
		Options     []option `json:"options"`
	}
	var qs []question
	for _, q := range in.Questions {
		cq := question{Question: q.Question, Header: q.Header, MultiSelect: q.IsMultiSelect}
		for _, raw := range q.Options {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				cq.Options = append(cq.Options, option{Label: s})
				continue
			}
			var o struct {
				Label, Text, Option, Value, Description string
			}
			if json.Unmarshal(raw, &o) == nil {
				label := o.Label
				for _, alt := range []string{o.Text, o.Option, o.Value} {
					if label == "" {
						label = alt
					}
				}
				cq.Options = append(cq.Options, option{Label: label, Description: o.Description})
			}
		}
		qs = append(qs, cq)
	}
	data, _ := json.Marshal(map[string]any{"questions": qs})
	return data
}
