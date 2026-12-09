package setup

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readJSONFile(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc map[string]any
	require.NoError(t, json.Unmarshal(data, &doc))
	return doc
}

func TestInstallAgy(t *testing.T) {
	user := t.TempDir()
	home := AgyHome(user)
	require.NoError(t, os.MkdirAll(filepath.Join(home, "config"), 0o700))
	require.NoError(t, os.WriteFile(agyHooksPath(home), []byte(`{"lint":{"PostToolUse":[{"matcher":"write_file","hooks":[{"command":"./lint.sh"}]}]}}`), 0o600))
	require.NoError(t, os.MkdirAll(filepath.Join(home, "antigravity-cli"), 0o700))
	require.NoError(t, os.WriteFile(agySettingsPath(home), []byte(`{"colorScheme":"dark","permissions":{"allow":["command(git)","command(/old/slack-mcp-server chat)"]}}`), 0o600))
	r := &fakeRunner{}
	bin := filepath.Join(user, "bin", "slack-mcp-server")

	res, err := InstallAgy(home, user, bin, r, testNow)
	require.NoError(t, err)
	assert.Equal(t, TypeAgy, res.Type)
	assert.Empty(t, res.Manual)

	skill, err := os.ReadFile(filepath.Join(home, "config", "skills", "slack-agent-chat", "SKILL.md"))
	require.NoError(t, err)
	assert.Contains(t, string(skill), bin+" chat")
	assert.Contains(t, string(skill), "ask_question")
	assert.NotContains(t, string(skill), "@BIN@")
	assert.FileExists(t, filepath.Join(home, "config", "skills", "slack-agent-chat", "COLLABORATION.md"))

	hooks := readJSONFile(t, agyHooksPath(home))
	assert.Contains(t, hooks, "lint", "other hooks kept")
	group, _ := hooks[agyHookGroup].(map[string]any)
	require.NotNil(t, group)
	env := EnvPath(home)
	pre := group["PreInvocation"].([]any)[0].(map[string]any)
	assert.Equal(t, HookCommand(bin, env, "agy-relay-hook"), pre["command"])
	ask := group["PreToolUse"].([]any)[0].(map[string]any)
	assert.Equal(t, "ask_question", ask["matcher"])
	assert.Equal(t, HookCommand(bin, env, "agy-ask-hook"), ask["hooks"].([]any)[0].(map[string]any)["command"])
	stop := group["Stop"].([]any)[0].(map[string]any)
	assert.Equal(t, HookCommand(bin, env, "agy-stop-hook"), stop["command"])

	settings := readJSONFile(t, agySettingsPath(home))
	assert.Equal(t, "dark", settings["colorScheme"])
	assert.Equal(t, []any{"command(git)", "command(" + bin + " chat)", "mcp(slack/*)"}, settings["permissions"].(map[string]any)["allow"])

	assert.Equal(t, []string{
		"agy mcp remove slack",
		"agy mcp add slack -- " + bin + " --transport stdio --env-file " + env,
	}, r.calls)
	assert.Equal(t, bin, ExistingBin([]Home{{Path: home, Type: TypeAgy}}))

	res, err = InstallAgy(home, user, bin, &fakeRunner{}, testNow)
	require.NoError(t, err)
	assert.Equal(t, []string{"MCP server registered with agy"}, res.Changed, "a re-run changes nothing")
}

func TestInstallAgyWithoutAgy(t *testing.T) {
	user := t.TempDir()
	res, err := InstallAgy(AgyHome(user), user, "/b/slack-mcp-server", &fakeRunner{missing: map[string]bool{"agy": true}}, testNow)
	require.NoError(t, err)
	assert.Equal(t, []string{"agy mcp add slack -- /b/slack-mcp-server --transport stdio --env-file " + EnvPath(AgyHome(user))}, res.Manual)
}

func TestRemoveAgyHooks(t *testing.T) {
	ours := HookCommand("/b/slack-mcp-server", "/h/.gemini/slack-mcp-server.env", "agy-stop-hook")
	doc := map[string]any{
		agyHookGroup: AgyHookGroup("/b/slack-mcp-server", "/h/.gemini/slack-mcp-server.env"),
		"mixed": map[string]any{"Stop": []any{
			map[string]any{"command": ours},
			map[string]any{"command": "say done"},
		}},
		"moved": map[string]any{"enabled": true, "Stop": []any{map[string]any{"command": ours}}},
	}
	assert.Equal(t, 5, removeAgyHooks(doc))
	assert.Equal(t, map[string]any{"mixed": map[string]any{"Stop": []any{map[string]any{"command": "say done"}}}}, doc)
	assert.Equal(t, 0, removeAgyHooks(doc))
}

func TestSetAgyPermissionsRemoves(t *testing.T) {
	doc := map[string]any{"permissions": map[string]any{"allow": []any{"command(/b/slack-mcp-server chat)", "mcp(slack/*)"}}}
	changed, err := setAgyPermissions(doc, "settings.json", nil)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Empty(t, doc)
	_, err = setAgyPermissions(map[string]any{"permissions": "x"}, "settings.json", nil)
	assert.Error(t, err)
}

func TestDetectTypeAgy(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".gemini")
	require.NoError(t, os.MkdirAll(filepath.Join(home, "antigravity-cli"), 0o700))
	assert.Equal(t, TypeAgy, DetectType(home))
}

func TestAgyStartScript(t *testing.T) {
	assert.Equal(t, "start-gemini-b", startScriptName("/u/.gemini", "gemini-b"))
	assert.Equal(t, "start-agy", startScriptName("/u/.gemini", "")) // bot not known
	assert.Equal(t, "start-claude-b", startScriptName("/u/.claude-b", "other"))
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "slack-mcp-server")
	repo := t.TempDir()
	root := singleQuote(repo)
	path, _, err := installStartScript(TypeAgy, "/u/.gemini", "gemini-b", "/u", bin, &root, "", testNow)
	require.NoError(t, err)
	data, _ := os.ReadFile(path)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(data), "AGY_ARGS=''", `AGY_ARGS='--model "pro x"'`, 1)), 0o755))
	fake := filepath.Join(dir, "fakebin")
	require.NoError(t, os.MkdirAll(fake, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(fake, "agy"), []byte("#!/bin/sh\npwd\nprintf '<%s>' \"$@\"\n"), 0o755))
	cmd := exec.Command("/bin/bash", path, "--repo-root", repo, "-c")
	cmd.Env = append(os.Environ(), "PATH="+fake+":"+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	real, _ := filepath.EvalSymlinks(repo)
	assert.Equal(t, real+"\n<--model><pro x><-c>", string(out))

	_, changed, err := installStartScript(TypeAgy, "/u/.gemini", "gemini-b", "/u", bin, nil, "", testNow)
	require.NoError(t, err)
	assert.False(t, changed, "keeps REPO_ROOT and AGY_ARGS")
}

func TestAgyStartAgyIsRenamedAfterTheBot(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin", "slack-mcp-server")
	backups := filepath.Join(dir, "backups")
	root := "'/r'"
	old, _, err := installStartScript(TypeAgy, "/u/.gemini", "", "/u", bin, &root, backups, testNow)
	require.NoError(t, err)
	assert.Equal(t, "start-agy", filepath.Base(old))
	data, _ := os.ReadFile(old)
	require.NoError(t, os.WriteFile(old, []byte(strings.Replace(string(data), "AGY_ARGS=''", "AGY_ARGS='--add-dir /p'", 1)), 0o755))

	path, changed, err := installStartScript(TypeAgy, "/u/.gemini", "gemini-b", "/u", bin, nil, backups, testNow)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, filepath.Join(dir, "bin", "start-gemini-b"), path)
	assert.NoFileExists(t, old)
	data, _ = os.ReadFile(path)
	assert.Contains(t, string(data), "export REPO_ROOT='/r'")
	assert.Contains(t, string(data), "AGY_ARGS='--add-dir /p'")
	assert.Contains(t, string(data), "# Usage: start-gemini-b ")
	kept, _ := filepath.Glob(filepath.Join(backups, "start-agy.bak-*"))
	assert.Len(t, kept, 1)

	_, changed, err = installStartScript(TypeAgy, "/u/.gemini", "gemini-b", "/u", bin, nil, backups, testNow)
	require.NoError(t, err)
	assert.False(t, changed)
}

func TestAddHomeAgyOnlyGemini(t *testing.T) {
	user := t.TempDir()
	other := filepath.Join(user, ".agy-b")
	require.NoError(t, os.MkdirAll(other, 0o700))
	p := &Scripted{Answers: []string{other, "3", "~/.gemini", "3"}} // agy at another path, then ~/.gemini
	h, err := addHome(Options{UserHome: user, P: p}, nil)
	require.NoError(t, err)
	assert.Equal(t, Home{Path: AgyHome(user), Type: TypeAgy}, h)
	assert.Contains(t, p.Out.String(), "agy always uses "+AgyHome(user))
	assert.NotContains(t, p.Out.String(), "default home", "~/.gemini is no default-home warning")
}
