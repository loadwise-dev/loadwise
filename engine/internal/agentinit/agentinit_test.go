package agentinit

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// sandbox gives the test its own home folder and git settings.
func sandbox(t *testing.T) (root, home string) {
	t.Helper()
	root, home = t.TempDir(), t.TempDir()
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_STATE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, home)
	}
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("CLINE_MCP_SETTINGS_PATH", "")
	writeFile(t, root, "package.json", "{}")
	return root, home
}

func writeFile(t *testing.T, root, file, content string) {
	t.Helper()
	filename := filepath.Join(root, file)
	if err := os.MkdirAll(filepath.Dir(filename), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filename, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestInstalledSchemaAtSearchBoundary(t *testing.T) {
	const localSchema = "./node_modules/loadwise/schema/loadwise.config.schema.json"
	temporary, home := sandbox(t)
	for _, name := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(name, temporary)
	}
	for _, boundary := range []string{home, temporary} {
		writeFile(t, boundary, localSchema, "{}")
		writeFile(t, boundary, "child/package.json", "{}")
		if got := InstalledSchema(boundary); got != localSchema {
			t.Errorf("own schema at %s = %q", boundary, got)
		}
		if got := InstalledSchema(filepath.Join(boundary, "child")); got != "" {
			t.Errorf("child inherited a boundary schema at %s: %q", boundary, got)
		}
	}
}

func readFile(t *testing.T, root, file string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, file))
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func integrate(t *testing.T, root, action string, tools ...string) (lines, warnings string) {
	t.Helper()
	var warned strings.Builder
	written, err := Integrations(root, Options{Hooks: action, MCP: action, Tools: tools, NodePath: "node",
		PackageRoot: root, Warnings: &warned})
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(written, "\n"), warned.String()
}

func installIntegrations(t *testing.T, root string) {
	t.Helper()
	writeFile(t, root, hookScript, "")
	writeFile(t, root, "node_modules/loadwise/"+installedCliScript, "")
}

func TestInstructions(t *testing.T) {
	root, _ := sandbox(t)
	writeFile(t, root, "AGENTS.md", "Mine\r\n")
	writeFile(t, root, "CLAUDE.md", "x\n  @AGENTS.md  \n")
	block := Block("ask", "- one\n- two")
	for _, expected := range []int{1, 0} {
		written, err := WriteInstructions(root, block)
		if err != nil || len(written) != expected {
			t.Fatalf("written %v %v", written, err)
		}
	}
	want := "Mine\r\n\r\n" + strings.ReplaceAll(block, "\n", "\r\n") + "\r\n"
	if got := readFile(t, root, "AGENTS.md"); got != want {
		t.Errorf("AGENTS.md: %q", got)
	}
	writeFile(t, root, "CLAUDE.md", "\xff\xfeA")
	writeFile(t, root, "AGENTS.md", "keep")
	if _, err := WriteInstructions(root, block); err == nil || !strings.Contains(err.Error(), notUTF8Reason) {
		t.Errorf("not UTF-8: %v", err)
	}
	if readFile(t, root, "AGENTS.md") != "keep" {
		t.Error("AGENTS.md changed although CLAUDE.md is unreadable")
	}
}

func TestLinkedInstructionsStayOneFile(t *testing.T) {
	root, _ := sandbox(t)
	writeFile(t, root, "AGENTS.md", "shared\n")
	if err := os.Link(filepath.Join(root, "AGENTS.md"), filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	if written, err := WriteInstructions(root, Block("auto", "- x")); err != nil || len(written) != 1 {
		t.Fatalf("written %v %v", written, err)
	}
	if agents, claude := readFile(t, root, "AGENTS.md"), readFile(t, root, "CLAUDE.md"); agents != claude || !strings.Contains(agents, "Mode: auto") {
		t.Errorf("split: %q %q", agents, claude)
	}
}

func TestSetUpAndRemove(t *testing.T) {
	root, home := sandbox(t)
	installIntegrations(t, root)
	mine := "{\r\n\t\"hooks\": {\r\n\t\t\"Stop\": []\r\n\t},\r\n\t\"2\": 1\r\n}\r\n"
	writeFile(t, root, ".claude/settings.json", mine)
	toml := "# mine\n[model]\nname = \"x\"\n"
	writeFile(t, root, ".codex/config.toml", toml)
	lines, _ := integrate(t, root, on, "codex", "cursor", "cline")
	if !strings.Contains(lines, "Configured: Claude Code (hook, MCP)") {
		t.Errorf("lines: %s", lines)
	}
	if again, _ := integrate(t, root, on, "codex", "cursor", "cline"); strings.Contains(again, "Wrote ") {
		t.Errorf("not idempotent: %s", again)
	}
	settings := readFile(t, root, ".claude/settings.json")
	if !strings.HasPrefix(settings, "{\r\n\t\"2\": 1,\r\n\t\"hooks\": {\r\n") {
		t.Errorf("indent, endings or integer key order: %q", settings)
	}
	integrate(t, root, off)
	if got, want := readFile(t, root, ".claude/settings.json"), "{\r\n\t\"2\": 1,\r\n\t\"hooks\": {\r\n\t\t\"Stop\": []\r\n\t}\r\n}\r\n"; got != want {
		t.Errorf("removal: %q", got)
	}
	if got := readFile(t, root, ".codex/config.toml"); got != toml {
		t.Errorf("toml removal: %q", got)
	}
	if PathExists(filepath.Join(root, ".cursor/hooks.json")) || PathExists(filepath.Join(home, ".cline")) {
		t.Error("files of ours were left, or the home folder was written without --global")
	}
}

func TestRefusedFilesStayAsTheyWere(t *testing.T) {
	for _, check := range []struct{ file, content, warning string }{
		{".claude/settings.json", "// x\n{}", "could not be parsed as JSON"},
		{".claude/settings.json", "{\"a\":\"b\tc\"}", "could not be parsed as JSON"},
		{".claude/settings.json", `{"a":"\ud800"}`, "could not be parsed as JSON"},
		{".mcp.json", "[]", "it is not a JSON object"},
		{".mcp.json", `{"mcpServers":null}`, `"mcpServers" value has an unexpected type`},
		{".claude/settings.json", `{"hooks":{"PostToolUse":{}}}`, `"PostToolUse" value has an unexpected type`},
		{".claude/settings.json", "\xff", notUTF8Reason},
		{".codex/config.toml", "mcp_servers = {}\n", "a form agent init does not edit"},
	} {
		root, _ := sandbox(t)
		installIntegrations(t, root)
		writeFile(t, root, check.file, check.content)
		_, warnings := integrate(t, root, on, "codex")
		if !strings.Contains(warnings, check.warning) || readFile(t, root, check.file) != check.content {
			t.Errorf("%q: %q", check.content, warnings)
		}
	}
}

func TestSetUpNeedsTheInstall(t *testing.T) {
	root, _ := sandbox(t)
	lines, warnings := integrate(t, root, on)
	if lines != "" || !strings.Contains(warnings, "npm install --save-dev loadwise") {
		t.Errorf("%q %q", lines, warnings)
	}
}

func TestSetUpRejectsDirectoryAtHookPath(t *testing.T) {
	repository, _ := sandbox(t)
	writeFile(t, repository, hookScript, "")
	root := filepath.Join(repository, "child")
	if err := os.MkdirAll(filepath.Join(root, hookScript), 0o755); err != nil {
		t.Fatal(err)
	}
	lines, warnings := integrate(t, root, on, "codex")
	if lines != "" || !strings.Contains(warnings, installHint) || PathExists(filepath.Join(root, ".codex/config.toml")) {
		t.Errorf("directory accepted as a hook: %q %q", lines, warnings)
	}
}

func TestMCPUsesHoistedCLIWithoutHook(t *testing.T) {
	repository, _ := sandbox(t)
	writeFile(t, repository, "node_modules/loadwise/"+installedCliScript, "")
	root := filepath.Join(repository, "child")
	if err := os.MkdirAll(filepath.Join(root, hookScript), 0o755); err != nil {
		t.Fatal(err)
	}
	var warnings strings.Builder
	lines, err := Integrations(root, Options{MCP: on, Warnings: &warnings})
	if err != nil || warnings.Len() != 0 || !strings.Contains(strings.Join(lines, "\n"), "Claude Code (MCP)") {
		t.Fatalf("MCP setup: %v %q %q", err, lines, warnings.String())
	}
	if !strings.Contains(readFile(t, root, ".mcp.json"), "../node_modules/loadwise/"+installedCliScript) ||
		PathExists(filepath.Join(root, ".claude/settings.json")) {
		t.Error("MCP setup did not use the hoisted CLI independently of the hook")
	}
}

func TestMixedSetupOnlyConfiguresInstalledEntryPoints(t *testing.T) {
	for _, test := range []struct{ installed, configured, written, skipped string }{
		{hookScript, "hook", ".claude/settings.json", ".mcp.json"},
		{"node_modules/loadwise/" + installedCliScript, "MCP", ".mcp.json", ".claude/settings.json"},
	} {
		root, _ := sandbox(t)
		writeFile(t, root, ".git", "gitdir: ../worktree")
		writeFile(t, root, test.installed, "")
		lines, warnings := integrate(t, root, on)
		if !strings.Contains(lines, "Claude Code ("+test.configured+")") || warnings != installHint+"\n" ||
			!PathExists(filepath.Join(root, test.written)) || PathExists(filepath.Join(root, test.skipped)) {
			t.Errorf("installed %s: %q %q", test.installed, lines, warnings)
		}
	}
}

func TestJunctionOutsideTheProjectIsRefused(t *testing.T) {
	root, _ := sandbox(t)
	writeFile(t, root, hookScript, "")
	outside := t.TempDir()
	link := filepath.Join(root, ".claude")
	if err := os.Symlink(outside, link); err != nil {
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, outside).CombinedOutput(); err != nil {
			t.Skip(string(output))
		}
	}
	_, err := Integrations(root, Options{Hooks: on, Warnings: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "outside project root") {
		t.Errorf("%v", err)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Error("wrote outside the project")
	}
}

func TestProjectEntries(t *testing.T) {
	root, _ := sandbox(t)
	got := jsv.MustStringify(portableServerConfig(root, &mcpTarget{projectVariable: "${workspaceFolder}"}), 0)
	want := `{"type":"stdio","command":"node","args":["${workspaceFolder}/node_modules/loadwise/dist/bin/loadwise.js","agent","mcp","${workspaceFolder}"]}`
	if got != want {
		t.Errorf("%s", got)
	}
}

func TestGitHook(t *testing.T) {
	root, _ := sandbox(t)
	if _, err := InstallHook(root, "loud"); err == nil || err.Error() != "--hook must be block, warn or off." {
		t.Errorf("%v", err)
	}
	if output, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Skip(string(output))
	}
	hook := ".git/hooks/pre-commit"
	writeFile(t, root, hook, "#!/bin/sh\nnpm test\nexit 0\n")
	for _, mode := range []string{"block", "warn"} {
		if _, err := InstallHook(root, mode); err != nil {
			t.Fatal(err)
		}
	}
	text := readFile(t, root, hook)
	if strings.Count(text, hookMarkers.start) != 1 || !strings.HasSuffix(text, hookMarkers.end+"\n\nexit 0\n") || !strings.Contains(text, "|| true") {
		t.Errorf("hook: %q", text)
	}
	if _, err := InstallHook(root, "off"); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, root, hook); got != "#!/bin/sh\nnpm test\n\nexit 0\n" {
		t.Errorf("removed: %q", got)
	}
}

func TestHookText(t *testing.T) {
	block := hookBlock("block", "-web/app")
	for _, part := range []string{`( cd "./-web/app" && `, "  elif [ -x ../../node_modules/.bin/loadwise ]; then", "|| exit 1"} {
		if !strings.Contains(block, part) {
			t.Errorf("missing %q in %q", part, block)
		}
	}
	for _, check := range []struct {
		existing    string
		unreachable bool
	}{
		{"#!/bin/sh\nexit 1\necho x\n", true},
		{"#!/bin/sh\nexec 2>&1\necho x\n", false},
		{"exit\n", false},
	} {
		if _, unreachable := withHookBlock(check.existing, block); unreachable != check.unreachable {
			t.Errorf("%q: %v", check.existing, unreachable)
		}
	}
}

// A session of another agent can be started from a Claude Code terminal and inherit the folder of that session's project.
func TestOnlyTheClaudeHookReadsClaudesProjectFolder(t *testing.T) {
	for _, tool := range []string{"claude", "copilot", "gemini", "codex", "cursor", "devin", "cline", "cline-cli"} {
		if reads := strings.Contains(hookCommand(tool), "CLAUDE_PROJECT_DIR"); reads != (tool == "claude") {
			t.Errorf("%s: reads CLAUDE_PROJECT_DIR: %v", tool, reads)
		}
	}
}
