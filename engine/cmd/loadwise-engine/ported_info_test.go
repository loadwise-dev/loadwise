package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestInformationOutput(t *testing.T) {
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOADWISE_PACKAGE_ROOT", root)
	info, err := readPackageInfo()
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		args           []string
		stdout, failed string
	}{
		{[]string{"--version"}, info.Version + "\n", ""},
		{[]string{"-v"}, info.Version + "\n", ""},
		{[]string{"--version", "x"}, "", "Usage: loadwise --version"},
		{[]string{"--help"}, "Documentation: " + info.Homepage + "\n", ""},
		{[]string{"-h", "anything"}, "Usage: loadwise [command] [options]\n", ""},
		{[]string{"perf", "editor"}, "", removedEditorMessage},
		{[]string{"explain", "--help"}, "Usage: loadwise explain <rule-id>", ""},
		{[]string{"lsp"}, "", "The scan engine does not run loadwise lsp."},
	} {
		stdout, _, err := informationOutput(check.args)
		switch {
		case check.failed != "":
			if err == nil || err.Error() != check.failed {
				t.Errorf("%q: %v", check.args, err)
			}
		case err != nil || !strings.Contains(stdout, check.stdout):
			t.Errorf("%q: %v %q", check.args, err, stdout)
		}
	}
}

func TestRenamedCommand(t *testing.T) {
	for _, check := range []struct {
		argv, rest []string
	}{
		{[]string{"perf", "migrations"}, nil},
		{[]string{"--report-crashes", "perf", "contracts", "--json"}, []string{"--report-crashes", "--json"}},
		{[]string{"--concurrency", "2", "perf", "migrations", "a b"}, []string{"--concurrency", "2", "a b"}},
	} {
		run, rest, note := renamedCommand(check.argv)
		if run == nil || !slices.Equal(rest, check.rest) || !strings.HasPrefix(note, "Note: `loadwise perf ") {
			t.Errorf("%q: %q %q", check.argv, rest, note)
		}
	}
	for _, argv := range [][]string{{"rel", "migrations"}, {"perf"}, {"perf", "editor"}, {"explain", "perf", "migrations"}} {
		if run, _, _ := renamedCommand(argv); run != nil {
			t.Errorf("%q is no renamed command", argv)
		}
	}
}
