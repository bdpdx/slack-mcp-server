package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdpdx/slack-mcp-server/pkg/agentchat"
)

const (
	TypeClaude = "claude"
	TypeCodex  = "codex"
	TypeAgy    = "agy" // Google Antigravity CLI
)

// agyDir is agy's home under the user's home. agy has no setting for
// another one, so it is the only agy home.
const agyDir = ".gemini"

// AgyHome is the agy home.
func AgyHome(userHome string) string { return filepath.Join(userHome, agyDir) }

// Home is a candidate agent home.
type Home struct {
	Path   string
	Type   string
	HasEnv bool
}

// EnvPath is the home's env file.
func EnvPath(home string) string { return filepath.Join(home, agentchat.EnvFileName) }

// ExpandPath expands a leading ~ and makes p absolute.
func ExpandPath(p, userHome string) (string, error) {
	p = strings.TrimSpace(p)
	switch {
	case p == "~":
		p = userHome
	case strings.HasPrefix(p, "~/"):
		p = filepath.Join(userHome, p[2:])
	}
	return filepath.Abs(p)
}

// DetectType guesses a home's agent type from its files.
func DetectType(path string) string {
	if exists(filepath.Join(path, "antigravity-cli")) || exists(filepath.Join(path, "config", "mcp_config.json")) {
		return TypeAgy
	}
	if _, err := os.Stat(filepath.Join(path, "config.toml")); err == nil {
		return TypeCodex
	}
	if _, err := os.Stat(filepath.Join(path, "settings.json")); err == nil {
		return TypeClaude
	}
	return ""
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

// defaultHomes are the agents' own default homes, which setup only uses
// when the user adds one and confirms it.
var defaultHomes = []struct{ dir, typ string }{{".claude", TypeClaude}, {".codex", TypeCodex}}

// defaultHomeType returns the agent type when path is ~/.claude or ~/.codex.
func defaultHomeType(path, userHome string) string {
	for _, d := range defaultHomes {
		if filepath.Clean(path) == filepath.Join(userHome, d.dir) {
			return d.typ
		}
	}
	return ""
}

// DiscoverHomes lists the saved homes that still exist. ~/.claude and
// ~/.codex are not looked for: the user adds them like any other home.
func DiscoverHomes(userHome string, st *State) []Home {
	var homes []Home
	for _, h := range st.Homes {
		if exists(h.Path) {
			homes = appendHome(homes, h.Path, h.Type)
		}
	}
	return homes
}

// standardHomes are the agents' own homes setup may find installed without
// a saved record: the default homes and agy's.
var standardHomes = append(slices.Clone(defaultHomes), struct{ dir, typ string }{agyDir, TypeAgy})

// InstalledHomes is DiscoverHomes plus ~/.claude, ~/.codex and ~/.gemini
// when they hold a slack-mcp-server.env, so a home installed before (and
// missing from the saved homes) still gets its binary path read and its
// listener restarted.
func InstalledHomes(userHome string, st *State) []Home {
	homes := DiscoverHomes(userHome, st)
	for _, d := range standardHomes {
		if p := filepath.Join(userHome, d.dir); exists(EnvPath(p)) {
			homes = appendHome(homes, p, d.typ)
		}
	}
	return homes
}

func appendHome(homes []Home, path, typ string) []Home {
	for _, h := range homes {
		if h.Path == path {
			return homes
		}
	}
	return append(homes, Home{Path: path, Type: typ, HasEnv: exists(EnvPath(path))})
}

// ExistingBin finds the binary path an earlier install used, from the hook
// commands in the homes' settings.json / hooks.json (agy: config/hooks.json).
func ExistingBin(homes []Home) string {
	for _, h := range homes {
		if h.Type == TypeAgy {
			if doc, err := readJSONObject(agyHooksPath(h.Path)); err == nil {
				for _, group := range doc {
					if bin := binFromHooks(group); bin != "" {
						return bin
					}
				}
			}
			continue
		}
		for _, f := range []string{"settings.json", "hooks.json"} {
			data, err := os.ReadFile(filepath.Join(h.Path, f))
			if err != nil {
				continue
			}
			var doc map[string]any
			if json.Unmarshal(data, &doc) != nil {
				continue
			}
			if bin := binFromHooks(doc["hooks"]); bin != "" {
				return bin
			}
		}
	}
	return ""
}

func binFromHooks(events any) string {
	evs, _ := events.(map[string]any)
	for _, list := range evs {
		entries, _ := list.([]any)
		for _, e := range entries {
			m, _ := e.(map[string]any)
			if cmd, _ := m["command"].(string); cmd != "" { // agy: a handler without a matcher entry
				if bin, ok := ourBin(cmd); ok {
					return bin
				}
			}
			hs, _ := m["hooks"].([]any)
			for _, h := range hs {
				hm, _ := h.(map[string]any)
				cmd, _ := hm["command"].(string)
				if bin, ok := ourBin(cmd); ok {
					return bin
				}
			}
		}
	}
	return ""
}
