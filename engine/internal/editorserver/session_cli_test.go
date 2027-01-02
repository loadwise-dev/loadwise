package editorserver

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionCLIRequiresScriptFile(t *testing.T) {
	directory := t.TempDir()
	script := filepath.Join(directory, "loadwise.js")
	if err := os.WriteFile(script, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var notice string
	session := scanSession{sessionOptions: sessionOptions{
		defaultCli: filepath.Join(directory, "bundled.js"),
		log:        func(message string) { notice = message },
	}}
	if chosen := session.chosenScript(settings{cli: script, cliFromProject: true}); chosen != script {
		t.Fatalf("expected project script, got %q", chosen)
	}
	if err := session.requireScript(script); err != nil {
		t.Fatal(err)
	}
	explicit := session.chosenScript(settings{cli: directory})
	if explicit != directory {
		t.Fatalf("explicit CLI was replaced with %q", explicit)
	}
	if err := session.requireScript(explicit); err == nil || !strings.Contains(err.Error(), "dist/bin/loadwise.js") {
		t.Fatalf("expected guidance for a directory, got %v", err)
	}
	fallback := session.chosenScript(settings{cli: directory, cliFromProject: true})
	if fallback != session.defaultCli || !strings.Contains(notice, "no longer a regular file") {
		t.Fatalf("expected bundled fallback, got %q and %q", fallback, notice)
	}
	if err := session.requireScript(fallback); err != nil {
		t.Fatal(err)
	}
}
