package setup

import (
	"fmt"
	"path/filepath"
	"regexp"
	"time"
)

// agy (Google's Antigravity CLI) keeps everything under ~/.gemini:
//
//   - config/hooks.json: hooks, as named groups of events. Setup owns the
//     slack-agent-chat group.
//   - config/skills/: global skills.
//   - antigravity-cli/settings.json: permissions; setup allows the chat
//     commands and the slack MCP server's tools.
//   - config/mcp_config.json: MCP servers, which `agy mcp` manages.

// agyHookGroup is the hooks.json group setup writes.
const agyHookGroup = "slack-agent-chat"

func agyHooksPath(home string) string { return filepath.Join(home, "config", "hooks.json") }
func agySettingsPath(home string) string {
	return filepath.Join(home, "antigravity-cli", "settings.json")
}

// AgyHookGroup is setup's hooks.json group. PreToolUse wraps its handlers in
// a matcher entry; the other events take handlers directly.
func AgyHookGroup(bin, envFile string) map[string]any {
	h := func(hook string) map[string]any {
		return map[string]any{"type": "command", "command": HookCommand(bin, envFile, hook), "timeout": 15}
	}
	return map[string]any{
		"PreInvocation": []any{h("agy-relay-hook")},
		"PreToolUse":    []any{map[string]any{"matcher": "ask_question", "hooks": []any{h("agy-ask-hook")}}},
		"Stop":          []any{h("agy-stop-hook")},
	}
}

// removeAgyHooks drops setup's group and any slack-mcp-server chat hook in
// other groups, keeping everything else, and counts the hooks removed.
func removeAgyHooks(doc map[string]any) int {
	removed := 0
	for name, raw := range doc {
		group, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		n := 0
		for event, list := range group {
			entries, ok := list.([]any)
			if !ok {
				continue
			}
			var kept []any
			for _, e := range entries {
				m, ok := e.(map[string]any)
				if !ok {
					kept = append(kept, e)
					continue
				}
				if cmd, _ := m["command"].(string); isOurHook(cmd) {
					n++
					continue
				}
				if hs, ok := m["hooks"].([]any); ok {
					var keep []any
					for _, h := range hs {
						hm, _ := h.(map[string]any)
						if cmd, _ := hm["command"].(string); isOurHook(cmd) {
							n++
						} else {
							keep = append(keep, h)
						}
					}
					if len(keep) == 0 {
						continue
					}
					cp := map[string]any{}
					for k, v := range m {
						cp[k] = v
					}
					cp["hooks"] = keep
					m = cp
				}
				kept = append(kept, m)
			}
			if len(kept) == 0 {
				delete(group, event)
			} else {
				group[event] = kept
			}
		}
		removed += n
		if name == agyHookGroup || (n > 0 && onlyEnabledLeft(group)) {
			delete(doc, name)
		}
	}
	return removed
}

// onlyEnabledLeft reports whether a hook group holds no events any more.
func onlyEnabledLeft(group map[string]any) bool {
	for k := range group {
		if k != "enabled" {
			return false
		}
	}
	return true
}

// agyAllowRe matches the permission rules setup adds, for any binary path.
var agyAllowRe = regexp.MustCompile(`^command\((\S*/)?slack-mcp-server chat\)$|^mcp\(slack/\*\)$`)

// agyAllowRules are the rules setup adds to permissions.allow.
func agyAllowRules(bin string) []string {
	return []string{"command(" + bin + " chat)", "mcp(slack/*)"}
}

// setAgyPermissions replaces setup's rules in doc's permissions.allow with
// rules (none removes them) and reports whether anything changed.
func setAgyPermissions(doc map[string]any, path string, rules []string) (bool, error) {
	var perms map[string]any
	if raw, ok := doc["permissions"]; ok && raw != nil {
		if perms, ok = raw.(map[string]any); !ok {
			return false, fmt.Errorf("%s: \"permissions\" is not a JSON object; fix it and run setup again", path)
		}
	} else {
		perms = map[string]any{}
	}
	var allow []any
	if raw, ok := perms["allow"]; ok && raw != nil {
		if allow, ok = raw.([]any); !ok {
			return false, fmt.Errorf("%s: \"permissions.allow\" is not a list; fix it and run setup again", path)
		}
	}
	var next []any
	for _, a := range allow {
		if s, ok := a.(string); ok && agyAllowRe.MatchString(s) {
			continue
		}
		next = append(next, a)
	}
	for _, r := range rules {
		next = append(next, r)
	}
	if fmt.Sprint(next) == fmt.Sprint(allow) {
		return false, nil
	}
	if len(next) == 0 {
		delete(perms, "allow")
	} else {
		perms["allow"] = next
	}
	if len(perms) == 0 {
		delete(doc, "permissions")
	} else {
		doc["permissions"] = perms
	}
	return true, nil
}

// InstallAgy installs the skill, hooks, permissions and MCP registration in
// the agy home. The env file is written separately.
func InstallAgy(home, userHome, bin string, r Runner, now time.Time) (Result, error) {
	res := Result{Home: home, Type: TypeAgy}
	hooksPath := agyHooksPath(home)
	hooks, err := readJSONObject(hooksPath)
	if err != nil {
		return res, err
	}
	settingsPath := agySettingsPath(home)
	settings, err := readJSONObject(settingsPath)
	if err != nil {
		return res, err
	}
	changed, err := InstallSkill(home, TypeAgy, bin, now)
	res.Changed = append(res.Changed, changed...)
	if err != nil {
		return res, err
	}
	removeAgyHooks(hooks)
	hooks[agyHookGroup] = AgyHookGroup(bin, EnvPath(home))
	if wrote, err := writeJSONObject(hooksPath, hooks, now); err != nil {
		return res, err
	} else if wrote {
		res.Changed = append(res.Changed, hooksPath)
	}
	if diff, err := setAgyPermissions(settings, settingsPath, agyAllowRules(bin)); err != nil {
		return res, err
	} else if diff {
		if _, err := writeJSONObject(settingsPath, settings, now); err != nil {
			return res, err
		}
		res.Changed = append(res.Changed, settingsPath+" (permissions.allow)")
	}
	manual, err := RegisterMCP(r, TypeAgy, home, userHome, bin)
	if err != nil {
		return res, err
	}
	if manual != "" {
		res.Manual = append(res.Manual, manual)
	} else {
		res.Changed = append(res.Changed, "MCP server registered with agy")
	}
	return res, nil
}
