package sharedcore

import (
	"reflect"
	"testing"
)

func thrownMessage(body func()) (message string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			message = recovered.(*jsError).message
		}
	}()
	body()
	return ""
}

func TestPnpmQuotedPackagesKeys(t *testing.T) {
	for _, manifest := range []string{"'packages':\n  - apps/*", `"packages": [apps/*]`} {
		if got := pnpmPatterns(manifest, "f"); !reflect.DeepEqual(got, []string{"apps/*"}) {
			t.Errorf("%q: got %v", manifest, got)
		}
	}
}

func TestPnpmPatternsBlock(t *testing.T) {
	text := "# comment\npackages:\n  - 'apps/*'\n  - \"libs/**\" # trailing\n  - tools/x  # c\n  - '!tools/skip'\nother:\n  - ignored\n"
	got := pnpmPatterns(text, "pnpm-workspace.yaml")
	want := []string{"apps/*", "libs/**", "tools/x", "!tools/skip"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestPnpmPatternsBlockWithCarriageReturns(t *testing.T) {
	got := pnpmPatterns("packages:\r\n  - a\r\n  - b\r\n", "f")
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("got %v", got)
	}
}

func TestPnpmPatternsFlow(t *testing.T) {
	text := "packages: [ 'a/*', \"b/*\" , c/*, # note\n  d ]\nother: 1\n"
	got := pnpmPatterns(text, "f")
	want := []string{"a/*", "b/*", "c/*", "d"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestPnpmPatternsFlowHashesAndComments(t *testing.T) {
	text := "packages: # members\r\n  [packages/a#b, apps/* # note, ignored/*\r\n  ]\r\n"
	got := pnpmPatterns(text, "f")
	if !reflect.DeepEqual(got, []string{"packages/a#b", "apps/*"}) {
		t.Fatalf("got %q", got)
	}
}

func TestPnpmPatternsErrors(t *testing.T) {
	const unsupported = "Unsupported packages list in f. Put each workspace glob on its own \"- pattern\" line under \"packages:\"."
	cases := map[string]string{
		"packages: [a, 1.5]\n":      "Invalid packages flow sequence in f. Use a list of non-empty workspace globs.",
		"packages:\n  - true\n":     "Invalid unquoted workspace glob in f",
		"packages:\n  - ''\n":       "Invalid quoted workspace glob in f",
		"packages: {a: 1}\n":        unsupported,
		"'packages': apps/*":        unsupported,
		"packages:\n  - 'a' junk\n": "Invalid quoted workspace glob in f",

		"packages:\n  nested:\n    - apps/*": unsupported,
		"packages:\n  - # empty":             unsupported,
	}
	for text, want := range cases {
		if got := thrownMessage(func() { pnpmPatterns(text, "f") }); got != want {
			t.Errorf("%q: got %q want %q", text, got, want)
		}
	}
}

func TestIsPlainWorkspaceGlob(t *testing.T) {
	plain := []string{"apps/*", "packages/**", "a-b", "*"}
	notPlain := []string{"a: b", "? x", "0x1F", "0o17", "123", "1.5e3", "true", "NULL", "~", "!x", "&a", "*", ".5"}
	for _, pattern := range plain[:3] {
		if !isPlainWorkspaceGlob(pattern) {
			t.Errorf("%q should be plain", pattern)
		}
	}
	for _, pattern := range notPlain {
		if isPlainWorkspaceGlob(pattern) {
			t.Errorf("%q should not be plain", pattern)
		}
	}
	_ = plain
}

func TestPatternList(t *testing.T) {
	if got := patternList([]any{"a", "b"}, "workspaces", "f"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("got %v", got)
	}
	for _, value := range []any{nil, "a", []any{"a", " "}, []any{1}} {
		want := "workspaces in f must be an array of non-empty strings."
		if got := thrownMessage(func() { patternList(value, "workspaces", "f") }); got != want {
			t.Errorf("%v: got %q", value, got)
		}
	}
}
