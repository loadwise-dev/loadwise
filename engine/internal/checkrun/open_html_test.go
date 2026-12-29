package checkrun

import (
	"os"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

func TestOpenFlagFormatResolution(t *testing.T) {
	dir := t.TempDir()
	opts, err := lwconfig.ParseCheckArgs([]string{"--open", dir}, dir, nil)
	if err != nil {
		t.Fatalf("expected --open to default to html, got error: %v", err)
	}
	if opts.Format != "html" {
		t.Fatalf("expected format html, got %q", opts.Format)
	}
	if _, err := lwconfig.ParseCheckArgs([]string{"--open", "--json", dir}, dir, nil); err == nil {
		t.Fatalf("expected --open --json to fail")
	}
	if _, err := lwconfig.ParseCheckArgs([]string{"--open", "--watch", dir}, dir, nil); err == nil {
		t.Fatalf("expected --open --watch to fail")
	}
}

func TestWriteAndOpenHTMLReport(t *testing.T) {
	prev := openBrowserFunc
	var opened string
	openBrowserFunc = func(file string) error {
		opened = file
		return nil
	}
	t.Cleanup(func() { openBrowserFunc = prev })

	file, err := writeAndOpenHTMLReport("<!doctype html><title>ok</title>")
	if err != nil {
		t.Fatalf("writeAndOpenHTMLReport failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(file) })
	if opened != file {
		t.Fatalf("expected opener called with %q, got %q", file, opened)
	}
	raw, err := os.ReadFile(file)
	if err != nil || !strings.Contains(string(raw), "<title>ok</title>") {
		t.Fatalf("unexpected html file contents: %q err=%v", string(raw), err)
	}
}
