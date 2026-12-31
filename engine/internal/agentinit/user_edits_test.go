package agentinit

// What a user wrote beside Loadwise's own settings stays.

import (
	"os/exec"
	"strings"
	"testing"
)

func TestServerUpdatesKeepUserKeysAndComments(t *testing.T) {
	root, _ := sandbox(t)
	writeFile(t, root, hookScript, "")
	toml := "[mcp_servers.loadwise]\ncommand = \"old\"\nenv = { A = \"1\" }\n\n# about other\n[mcp_servers.other]\ncommand = \"x\"\n"
	writeFile(t, root, ".codex/config.toml", toml)
	writeFile(t, root, ".mcp.json", `{"mcpServers":{"loadwise":{"command":"old","env":{"A":"1"}}}}`)
	integrate(t, root, on, "codex")
	written, settings := readFile(t, root, ".codex/config.toml"), readFile(t, root, ".mcp.json")
	for _, part := range []string{"command = \"node\"\nargs = [", "env = { A = \"1\" }\n\n# about other\n[mcp_servers.other]\n"} {
		if !strings.Contains(written, part) {
			t.Errorf("missing %q in %q", part, written)
		}
	}
	if !strings.Contains(settings, `"A": "1"`) || !strings.Contains(settings, `"command": "node"`) || strings.Contains(settings, "old") {
		t.Errorf("settings: %s", settings)
	}
	if again, _ := integrate(t, root, on, "codex"); strings.Contains(again, "Wrote ") {
		t.Errorf("not idempotent: %s", again)
	}
	integrate(t, root, off)
	if got := readFile(t, root, ".codex/config.toml"); got != "# about other\n[mcp_servers.other]\ncommand = \"x\"\n" {
		t.Errorf("removed: %q", got)
	}
}

func TestShellShebangs(t *testing.T) {
	for line, shell := range map[string]bool{
		"#!/bin/sh": true, "#! /bin/bash -e": true, "#!/usr/bin/env bash": true, "#!/usr/bin/env -S LANG=C zsh -e": true,
		"#!/bin/dash": true, "#!/usr/bin/ksh": true, "#!C:/Program Files/Git/usr/bin/sh.exe": true, "#!/bin/sh\r": true,
		"#!/usr/bin/env python3": false, "#!/usr/bin/python /opt/sh": false, "#!/usr/bin/env node": false,
		"#!/usr/bin/fish": false, "#!/opt/sh/python": false, "#!/usr/bin/env -S node --bash": false,
	} {
		if shellShebang.MatchString(line+"\n") != shell {
			t.Errorf("%q: want %v", line, shell)
		}
	}
}

func TestHookInAnotherLanguageIsNotEdited(t *testing.T) {
	root, _ := sandbox(t)
	if output, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Skip(string(output))
	}
	hook := ".git/hooks/pre-commit"
	python := "#!/usr/bin/env python3\nprint('x')\n"
	writeFile(t, root, hook, python)
	_, err := InstallHook(root, "warn")
	if err == nil || !strings.Contains(err.Error(), "is not a shell script (#!/usr/bin/env python3)") || !strings.Contains(err.Error(), checkCommand+" || true") {
		t.Errorf("%v", err)
	}
	if got := readFile(t, root, hook); got != python {
		t.Errorf("hook: %q", got)
	}
	writeFile(t, root, hook, "npm test\n")
	if _, err := InstallHook(root, "warn"); err != nil || !strings.Contains(readFile(t, root, hook), hookMarkers.start) {
		t.Errorf("a hook without a shebang: %v", err)
	}
}
