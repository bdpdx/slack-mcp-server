package agentchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Google's Antigravity CLI (agy) runs a language server for each session.
// Every command the agent runs gets its address (ANTIGRAVITY_LS_ADDRESS), a
// CSRF token (ANTIGRAVITY_CSRF_TOKEN) and the conversation's ID, and agy's
// `agentapi send-message` posts into that conversation through the server.
// A message arrives as a system message: it joins a running turn, or starts
// one when the session is idle. The server goes away with the agy process.

// agyMaxPart keeps each send-message argument well under Linux's 128 KiB
// limit for one argument.
const agyMaxPart = 32 * 1024

// agySession reads the calling agy session from its environment. A subagent
// conversation may not watch: the top-level agent does.
func agySession(getenv func(string) string) (*Subscription, error) {
	conv := getenv("ANTIGRAVITY_CONVERSATION_ID")
	addr, tok := getenv("ANTIGRAVITY_LS_ADDRESS"), getenv("ANTIGRAVITY_CSRF_TOKEN")
	if addr == "" || tok == "" {
		return nil, errors.New("ANTIGRAVITY_LS_ADDRESS and ANTIGRAVITY_CSRF_TOKEN must be set; this agy session cannot receive messages")
	}
	var meta struct {
		RootConversationID string `json:"rootConversationId"`
	}
	if raw := getenv("ANTIGRAVITY_SOURCE_METADATA"); raw != "" && json.Unmarshal([]byte(raw), &meta) == nil &&
		meta.RootConversationID != "" && meta.RootConversationID != conv {
		return nil, fmt.Errorf("a subagent conversation (root %s) cannot watch Slack; the top-level agent watches", meta.RootConversationID)
	}
	return &Subscription{SessionID: conv, Kind: KindAgy, Socket: addr, Token: tok, Exe: getenv("ANTIGRAVITY_AGENTAPI_EXE")}, nil
}

// agyExe is the agy binary to run agentapi with: the one the session named,
// else agy on PATH.
func agyExe(sub *Subscription) (string, error) {
	if sub.Exe != "" {
		if _, err := os.Stat(sub.Exe); err == nil {
			return sub.Exe, nil
		}
	}
	if p, err := exec.LookPath("agy"); err == nil {
		return p, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		if p := filepath.Join(home, ".local", "bin", "agy"); fileExists(p) {
			return p, nil
		}
	}
	return "", errors.New("agy not found")
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// agyEnv is the environment for agentapi: the listener's own (already
// neutral), without any inherited Antigravity session, plus sub's server.
func agyEnv(sub *Subscription) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ANTIGRAVITY_") {
			env = append(env, kv)
		}
	}
	return append(env, "ANTIGRAVITY_LS_ADDRESS="+sub.Socket, "ANTIGRAVITY_CSRF_TOKEN="+sub.Token)
}

// agentapi runs `agy agentapi args...` against sub's server.
func agentapi(ctx context.Context, sub *Subscription, args ...string) error {
	exe, err := agyExe(sub)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, append([]string{"agentapi"}, args...)...)
	cmd.Env = agyEnv(sub)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	msg := strings.TrimSpace(string(out))
	var resp struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(out, &resp) == nil && resp.Error != "" {
		msg = resp.Error
	}
	if agyGone(msg) {
		return fmt.Errorf("%w: %s", ErrSessionGone, msg)
	}
	return fmt.Errorf("agy agentapi %s: %v: %s", args[0], err, msg)
}

// agyGone reports whether an agentapi error means the session has ended:
// its server is gone, or the port now belongs to another session (which
// refuses the old token).
func agyGone(msg string) bool {
	for _, s := range []string{"connection refused", "Unauthenticated", "code = NotFound"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// DeliverAgy posts text into an agy conversation, in parts small enough to
// pass as one argument each.
func DeliverAgy(ctx context.Context, sub *Subscription, text string) error {
	parts := splitNotice(text, agyMaxPart)
	for i, p := range parts {
		if i > 0 {
			p = fmt.Sprintf("%s (continued, part %d of %d)\n%s", noticeMarker, i+1, len(parts), p)
		}
		if err := agentapi(ctx, sub, "send-message", sub.SessionID, p); err != nil {
			return err
		}
	}
	return nil
}

// splitNotice splits text into parts of at most max bytes, at line breaks
// where it can, never inside a UTF-8 sequence.
func splitNotice(text string, max int) []string {
	var parts []string
	for len(text) > max {
		cut := strings.LastIndexByte(text[:max], '\n') + 1
		if cut <= 0 {
			cut = max
			for cut > 0 && text[cut]&0xC0 == 0x80 { // continuation byte
				cut--
			}
		}
		parts = append(parts, text[:cut])
		text = text[cut:]
	}
	return append(parts, text)
}

// AgySessionAlive reports whether sub's agy session still runs: its server
// answers, and still knows the conversation and the token.
func AgySessionAlive(ctx context.Context, sub *Subscription) (bool, error) {
	conn, err := net.DialTimeout("tcp", sub.Socket, 2*time.Second)
	if err != nil {
		return false, nil
	}
	conn.Close()
	err = agentapi(ctx, sub, "get-conversation-metadata", sub.SessionID)
	if errors.Is(err, ErrSessionGone) {
		return false, nil
	}
	return err == nil, err
}
