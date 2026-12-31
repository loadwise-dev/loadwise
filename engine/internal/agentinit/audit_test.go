package agentinit

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClaudeImportsAgentsOnce(t *testing.T) {
	root, _ := sandbox(t)
	writeFile(t, root, "AGENTS.md", "# Team notes\n")
	writeFile(t, root, "CLAUDE.md", "# Claude notes\n")
	if _, err := WriteInstructions(root, Block("ask", "- x")); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, root, "CLAUDE.md"); got != "# Claude notes\n\n@AGENTS.md\n" {
		t.Errorf("%q", got)
	}
}

func TestOtherHardLinksAreRefused(t *testing.T) {
	root, _ := sandbox(t)
	unrelated := filepath.Join(t.TempDir(), "other.md")
	writeFile(t, filepath.Dir(unrelated), "other.md", "untouched")
	agents := filepath.Join(root, "AGENTS.md")
	if err := os.Link(unrelated, agents); err != nil {
		t.Skip(err)
	}
	refused := func() {
		t.Helper()
		if _, err := WriteInstructions(root, Block("ask", "- x")); err == nil || !strings.Contains(err.Error(), "hard-linked") {
			t.Error(err)
		}
		if content, err := os.ReadFile(unrelated); err != nil || string(content) != "untouched" {
			t.Errorf("%q %v", content, err)
		}
	}
	refused()
	// A third name is refused even when two of them are AGENTS.md and CLAUDE.md.
	if err := os.Link(agents, filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	refused()
}

func TestFailedFlushRestoresBothLinkedNames(t *testing.T) {
	root, _ := sandbox(t)
	writeFile(t, root, "AGENTS.md", "existing")
	if err := os.Link(filepath.Join(root, "AGENTS.md"), filepath.Join(root, "CLAUDE.md")); err != nil {
		t.Skip(err)
	}
	previous := flushFile
	t.Cleanup(func() { flushFile = previous })
	calls := 0
	flushFile = func(file *os.File) error {
		if calls++; calls == 1 {
			return errors.New("flush failed")
		}
		return previous(file)
	}
	if _, err := WriteInstructions(root, Block("ask", "- x")); err == nil || !strings.Contains(err.Error(), "flush failed") {
		t.Error(err)
	}
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if got := readFile(t, root, name); got != "existing" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestStartMarkerWithoutItsEndKeepsTheUserText(t *testing.T) {
	pair := markers{"<!-- start -->", "<!-- end -->"}
	block := "<!-- start -->\nnew\n<!-- end -->"
	damaged := "# Notes\n\n<!-- start -->\nold body\n\nUser text that must stay.\n"
	if got, _ := replaceBlocks(damaged, pair, &block); got != "# Notes\n\n"+block+"\nold body\n\nUser text that must stay.\n" {
		t.Errorf("%q", got)
	}
	appended := damaged + "\n" + block + "\n"
	if got, found := replaceBlocks(appended, pair, &block); !found || !strings.Contains(got, "User text that must stay.") || strings.Count(got, pair.start) != 1 {
		t.Errorf("%q", got)
	}
	if got, found := replaceBlocks(appended, pair, nil); !found || strings.Contains(got, pair.start) || !strings.Contains(got, "User text that must stay.") {
		t.Errorf("%q", got)
	}
}
