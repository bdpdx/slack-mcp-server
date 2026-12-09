package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStartScriptName(t *testing.T) {
	assert.Equal(t, "start-codex", startScriptName("/u/.codex", ""))
	assert.Equal(t, "start-claude-b", startScriptName("/u/.claude-b", ""))
	assert.Equal(t, "start-codex-test", startScriptName("/u/.codex-test", ""))
	assert.Equal(t, "start-agents", startScriptName("/u/agents", ""))
}

// runStart writes the script for home into a temp bin dir with a fake codex
// that prints its working directory, CODEX_HOME and arguments, then runs it
// under /bin/bash (macOS's bash 3.2 in production).
func runStart(t *testing.T, repoRoot string, args ...string) (string, error) {
	return runStartIn(t, "", repoRoot, args...)
}

func runStartIn(t *testing.T, cwd, repoRoot string, args ...string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	fake := "#!/bin/bash\necho \"cwd=$(pwd -P) home=$CODEX_HOME root=$REPO_ROOT\"\nfor a in \"$@\"; do echo \"arg=$a\"; done\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "codex"), []byte(fake), 0o755))
	script := filepath.Join(bin, "start-codex-test")
	require.NoError(t, os.WriteFile(script, renderStartScript(TypeCodex, "/u/.codex-test", "", "/u", repoRoot, "''"), 0o755))
	cmd := exec.Command("/bin/bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	cmd.Dir = cwd
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestStartScriptRunsCodex(t *testing.T) {
	proj := t.TempDir()
	real, err := filepath.EvalSymlinks(proj)
	require.NoError(t, err)

	out, err := runStart(t, "''", "-m", "daybreak", "--repo-root", proj, "resume", "--last", "--", "-m", "x")
	require.NoError(t, err, out)
	assert.Contains(t, out, "cwd="+real+" home=/u/.codex-test root="+proj)
	assert.Equal(t, "arg=--remote\narg=unix://\narg=-C\narg="+proj+"\narg=-m\narg=gpt-daybreak-blue-latest\narg=resume\narg=--last\narg=-m\narg=x\n",
		out[strings.Index(out, "arg="):], "daybreak alias; extra args and everything after -- pass through")

	out, err = runStart(t, "'"+proj+"'")
	require.NoError(t, err, out)
	assert.NotContains(t, out, "arg=-m", "no model unless -m is given")
	assert.Contains(t, out, "arg="+proj, "REPO_ROOT from the file is used")

	other := t.TempDir()
	out, err = runStart(t, "'"+proj+"'", "--repo-root", other, "--model", "gpt-x")
	require.NoError(t, err, out)
	assert.Contains(t, out, "root="+other, "--repo-root overrides REPO_ROOT")
	assert.Contains(t, out, "arg=gpt-x", "other model names pass unchanged")
}

// With no -p and no REPO_ROOT, the current directory is the project.
func TestStartScriptDefaultsToCurrentDirectory(t *testing.T) {
	cwd := t.TempDir()
	real, err := filepath.EvalSymlinks(cwd)
	require.NoError(t, err)
	out, err := runStartIn(t, cwd, "''")
	require.NoError(t, err, out)
	assert.Contains(t, out, "cwd="+real)
	assert.Contains(t, out, "arg=-C\narg="+real)
}

func TestStartScriptRejectsBadArguments(t *testing.T) {
	out, err := runStart(t, "''", "--repo-root", "/nonexistent/dir")
	assert.Error(t, err)
	assert.Contains(t, out, "is not a directory")

	out, err = runStart(t, "''", "-m")
	assert.Error(t, err)
	assert.Contains(t, out, "-m needs a model name")
}

// Re-running setup rewrites the script but keeps a REPO_ROOT the user set.
func TestInstallStartScriptKeepsRepoRoot(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin", "slack-mcp-server")
	path, changed, err := installStartScript(TypeCodex, "/u/.codex-test", "", "/u", bin, nil, "", testNow)
	require.NoError(t, err)
	assert.True(t, changed)
	assert.Equal(t, filepath.Join(filepath.Dir(bin), "start-codex-test"), path)
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o755), info.Mode().Perm())

	data, _ := os.ReadFile(path)
	edited := strings.Replace(string(data), "export REPO_ROOT=''", `export REPO_ROOT="$HOME/code/my-project"`, 1)
	require.NoError(t, os.WriteFile(path, []byte(edited), 0o755))
	_, changed, err = installStartScript(TypeCodex, "/u/.codex-test", "", "/u", bin, nil, "", testNow)
	require.NoError(t, err)
	assert.False(t, changed, "nothing else to update")
	data, _ = os.ReadFile(path)
	assert.Contains(t, string(data), `export REPO_ROOT="$HOME/code/my-project"`)
}

// A changed script's backup goes to the backup directory, not beside the
// script on PATH.
func TestInstallStartScriptBacksUpOutsideBinDir(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin", "slack-mcp-server")
	backups := filepath.Join(t.TempDir(), ".install", "backups")
	path, _, err := installStartScript(TypeCodex, "/u/.codex-test", "", "/u", bin, nil, backups, testNow)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/bash\n# old\n"), 0o755))
	_, changed, err := installStartScript(TypeCodex, "/u/.codex-test", "", "/u", bin, nil, backups, testNow)
	require.NoError(t, err)
	assert.True(t, changed)
	beside, _ := filepath.Glob(path + ".bak-*")
	assert.Empty(t, beside, "no backup next to the script")
	saved, _ := filepath.Glob(filepath.Join(backups, "start-codex-test.bak-*"))
	require.Len(t, saved, 1)
	data, _ := os.ReadFile(saved[0])
	assert.Equal(t, "#!/bin/bash\n# old\n", string(data))
	info, _ := os.Stat(saved[0])
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "backup is not executable")
}

// runClaudeStart runs the Claude Code script for /u/.claude-b in cwd with a
// fake claude that prints its working directory, CLAUDE_CONFIG_DIR and
// arguments.
func runClaudeStart(t *testing.T, cwd, repoRoot string, args ...string) (string, error) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	fake := "#!/bin/bash\necho \"cwd=$(pwd -P) config=$CLAUDE_CONFIG_DIR root=$REPO_ROOT\"\nfor a in \"$@\"; do echo \"arg=$a\"; done\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(fake), 0o755))
	script := filepath.Join(bin, "start-claude-b")
	require.NoError(t, os.WriteFile(script, renderStartScript(TypeClaude, "/u/.claude-b", "", "/u", repoRoot, "''"), 0o755))
	cmd := exec.Command("/bin/bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
	cmd.Dir = cwd
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestClaudeStartScriptRunsClaude(t *testing.T) {
	proj := t.TempDir()
	real, err := filepath.EvalSymlinks(proj)
	require.NoError(t, err)

	out, err := runClaudeStart(t, "", "''", "--repo-root", proj, "-r", "-p", "hi", "--", "--repo-root", "x")
	require.NoError(t, err, out)
	assert.Contains(t, out, "cwd="+real+" config=/u/.claude-b root="+proj)
	assert.Equal(t, "arg=-r\narg=-p\narg=hi\narg=--repo-root\narg=x\n", out[strings.Index(out, "arg="):],
		"claude's own -r and -p pass through, everything after -- does too, and nothing else is added")

	other := t.TempDir()
	out, err = runClaudeStart(t, "", "'"+proj+"'", "--repo-root", other)
	require.NoError(t, err, out)
	assert.Contains(t, out, "root="+other, "--repo-root overrides REPO_ROOT")
	assert.NotContains(t, out, "arg=", "no arguments of its own")

	cwd := t.TempDir()
	realCwd, err := filepath.EvalSymlinks(cwd)
	require.NoError(t, err)
	out, err = runClaudeStart(t, cwd, "''")
	require.NoError(t, err, out)
	assert.Contains(t, out, "cwd="+realCwd, "no -p and no REPO_ROOT: the current directory")

	out, err = runClaudeStart(t, "", "''", "--repo-root", "/nonexistent/dir")
	assert.Error(t, err)
	assert.Contains(t, out, "is not a directory")
}

func TestInstallClaudeStartScriptKeepsRepoRoot(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin", "slack-mcp-server")
	path, _, err := installStartScript(TypeClaude, "/u/.claude-b", "", "/u", bin, nil, "", testNow)
	require.NoError(t, err)
	data, _ := os.ReadFile(path)
	assert.Contains(t, string(data), "export CLAUDE_CONFIG_DIR='/u/.claude-b'")
	assert.NotContains(t, string(data), "codex")
	edited := strings.Replace(string(data), "export REPO_ROOT=''", `export REPO_ROOT=~/code/x`, 1)
	require.NoError(t, os.WriteFile(path, []byte(edited), 0o755))
	_, changed, err := installStartScript(TypeClaude, "/u/.claude-b", "", "/u", bin, nil, "", testNow)
	require.NoError(t, err)
	assert.False(t, changed)
}

// The default home runs claude without CLAUDE_CONFIG_DIR, even one inherited.
func TestClaudeStartScriptDefaultHomeUnsetsConfigDir(t *testing.T) {
	script := renderStartScript(TypeClaude, "/u/.claude", "", "/u", "''", "''")
	assert.Contains(t, string(script), "unset CLAUDE_CONFIG_DIR")
	assert.NotContains(t, string(script), "export CLAUDE_CONFIG_DIR")

	bin := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.MkdirAll(bin, 0o700))
	fake := "#!/bin/bash\necho \"config=${CLAUDE_CONFIG_DIR-unset}\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "claude"), []byte(fake), 0o755))
	path := filepath.Join(bin, "start-claude")
	require.NoError(t, os.WriteFile(path, script, 0o755))
	cmd := exec.Command("/bin/bash", path, "--repo-root", t.TempDir())
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin", "CLAUDE_CONFIG_DIR=/inherited")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Equal(t, "config=unset\n", string(out))
}

func TestDisplayRepoRoot(t *testing.T) {
	assert.Equal(t, "", displayRepoRoot("''"))
	assert.Equal(t, "", displayRepoRoot(`""`))
	assert.Equal(t, "/a b/c", displayRepoRoot("'/a b/c'"))
	assert.Equal(t, `"$HOME/x"`, displayRepoRoot(`"$HOME/x"`), "anything else is shown as written")
	assert.Equal(t, `'it'\''s'`, displayRepoRoot(`'it'\''s'`))
}

// A script written when the variable was PROJECT_ROOT keeps its value as
// REPO_ROOT.
func TestInstallStartScriptCarriesOverProjectRoot(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin", "slack-mcp-server")
	path := startScriptPath(bin, "/u/.codex-test", "")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/bash\nexport PROJECT_ROOT='/old/repo'\n"), 0o755))
	raw, ok := currentRepoRoot(path)
	assert.True(t, ok)
	assert.Equal(t, "'/old/repo'", raw)
	_, _, err := installStartScript(TypeCodex, "/u/.codex-test", "", "/u", bin, nil, "", testNow)
	require.NoError(t, err)
	data, _ := os.ReadFile(path)
	assert.Contains(t, string(data), "export REPO_ROOT='/old/repo'\n")
	assert.NotContains(t, string(data), "PROJECT_ROOT")
}

// runDefaultArgs runs a home's script with defaultArgs set and returns the
// arguments the fake agent received.
func runDefaultArgs(t *testing.T, typ, defaultArgs string, args ...string) []string {
	t.Helper()
	name, home := "codex", "/u/.codex-test"
	if typ == TypeClaude {
		name, home = "claude", "/u/.claude-b"
	}
	bin := t.TempDir()
	fake := "#!/bin/bash\nfor a in \"$@\"; do echo \"$a\"; done\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(fake), 0o755))
	script := filepath.Join(bin, "start")
	require.NoError(t, os.WriteFile(script, renderStartScript(typ, home, "", "/u", "''", defaultArgs), 0o755))
	cmd := exec.Command("/bin/bash", append([]string{script}, args...)...)
	cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin", "CLAUDE_ARGS=--inherited", "CODEX_ARGS=--inherited")
	cmd.Dir = bin
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.Split(strings.TrimRight(string(out), "\n"), "\n")
}

func TestStartScriptDefaultArgs(t *testing.T) {
	got := runDefaultArgs(t, TypeClaude, `'--foo bar --baz "two words"'`, "--last", "wins")
	assert.Equal(t, []string{"--foo", "bar", "--baz", "two words", "--last", "wins"}, got,
		"quotes group words, and command-line arguments come last")

	got = runDefaultArgs(t, TypeCodex, `'--foo bar'`, "-m", "daybreak", "resume")
	assert.Equal(t, []string{"--foo", "bar", "resume"}, got[6:], "after -m, before the rest")

	got = runDefaultArgs(t, TypeCodex, `'--foo bar'`, "resume")
	assert.Equal(t, []string{"--foo", "bar", "resume"}, got[4:])

	assert.Equal(t, []string{"x"}, runDefaultArgs(t, TypeClaude, "''", "x"), "none set, nothing added, nothing inherited")
}

func TestInstallStartScriptKeepsDefaultArgs(t *testing.T) {
	for _, tc := range []struct{ typ, home, name string }{
		{TypeClaude, "/u/.claude-b", "CLAUDE_ARGS"},
		{TypeCodex, "/u/.codex-test", "CODEX_ARGS"},
	} {
		for _, val := range []string{
			`'--foo bar --baz "two words"'`,
			`"--model $MODEL"`,
			`'it'\''s --x'`,
			"'--foo\n  --bar'",
		} {
			bin := filepath.Join(t.TempDir(), "bin", "slack-mcp-server")
			path, _, err := installStartScript(tc.typ, tc.home, "", "/u", bin, nil, "", testNow)
			require.NoError(t, err)
			data, _ := os.ReadFile(path)
			assert.Contains(t, string(data), tc.name+"=''\n", "new scripts have the variable, empty")
			edited := strings.Replace(string(data), tc.name+"=''", tc.name+"="+val, 1)
			require.NoError(t, os.WriteFile(path, []byte(edited), 0o755))

			_, changed, err := installStartScript(tc.typ, tc.home, "", "/u", bin, nil, "", testNow)
			require.NoError(t, err)
			assert.False(t, changed, val)
			data, _ = os.ReadFile(path)
			assert.Equal(t, edited, string(data))
		}
	}
}

// A script from before the variable existed gets it, empty.
func TestInstallStartScriptAddsDefaultArgs(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "bin", "slack-mcp-server")
	path := startScriptPath(bin, "/u/.claude-b", "")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/bash\nexport REPO_ROOT='/r'\n"), 0o755))
	_, _, err := installStartScript(TypeClaude, "/u/.claude-b", "", "/u", bin, nil, "", testNow)
	require.NoError(t, err)
	data, _ := os.ReadFile(path)
	assert.Contains(t, string(data), "export REPO_ROOT='/r'\nCLAUDE_ARGS=''\n")
}
