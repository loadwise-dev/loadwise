package checkrun

import (
	"os"
	"path/filepath"
	"runtime"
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

func TestXdgOpenIsLookedUpOutsideTheProject(t *testing.T) {
	root := t.TempDir()
	// Windows only finds programs with an extension of PATHEXT.
	name := "xdg-open"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	place := func(folder string) string {
		directory := filepath.Join(root, filepath.FromSlash(folder))
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return directory
	}
	system, packages := place("run/current-system/sw/bin"), place("node_modules/.bin")
	place("relative")
	t.Chdir(root)
	search := strings.Join([]string{"relative", packages, filepath.Join(root, "missing"), system}, string(os.PathListSeparator))
	if got, want := xdgOpen(search), filepath.Join(system, name); got != want {
		t.Errorf("xdg-open = %q, want %q", got, want)
	}
	if got := xdgOpen(packages); got != "/usr/bin/xdg-open" {
		t.Errorf("without a program of the system: %q", got)
	}
}
