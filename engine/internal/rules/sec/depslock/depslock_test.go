package depslock

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

func listed(t *testing.T, request Request) string {
	t.Helper()
	result, err := Read(request)
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{}
	for _, entry := range result.Packages {
		lines = append(lines, fmt.Sprintf("%s@%s line=%d direct=%t dev=%t traces=%d", entry.Name, entry.Version, entry.Line, entry.Direct, entry.Dev, len(entry.Traces)))
	}
	return strings.Join(lines, "\n")
}

func TestReadEveryFormat(t *testing.T) {
	for name, scenario := range map[string]struct {
		request Request
		want    string
	}{
		"npm": {Request{Format: "npm", Text: "{\"lockfileVersion\":3,\"packages\":{\"\":{\"dependencies\":{\"a\":\"1\"}},\n\"node_modules/a\":{\"version\":\"1.0.0\",\"dependencies\":{\"b\":\"1\"}},\n\"node_modules/b\":{\"version\":\"2.0.0\",\"dev\":true}}}"},
			"\"a\"@\"1.0.0\" line=2 direct=true dev=false traces=0\n\"b\"@\"2.0.0\" line=3 direct=false dev=true traces=1"},
		"pnpm": {Request{Format: "pnpm", Text: "dependencies:\r\n  a:\r\n    version: 1.0.0\r\npackages:\r\n  /a@1.0.0: {dev: false}\r\n"},
			"\"a\"@\"1.0.0\" line=5 direct=true dev=false traces=0"},
		"yarn": {Request{Format: "yarn", Text: "a@^1, \"b@npm:c@^2\":\n  version \"1.0.0\"\n", Manifest: []byte(`{"devDependencies":{"a":"^1"}}`)},
			"\"a\"@\"1.0.0\" line=1 direct=true dev=true traces=0"},
		"cargo": {Request{Format: "cargo", Text: "version = 4\n[[package]]\nname = \"a\"\nversion = \"1.0.0\"\nsource = \"sparse+https://index.crates.io/\"\n"},
			"\"a\"@\"1.0.0\" line=2 direct=false dev=false traces=0"},
		"deno": {Request{Format: "deno", DefaultRegistry: true, Text: "{\"version\":\"5\",\"npm\":{\n\"a@1.0.0_b@2.0.0\": {}}}"},
			"\"a\"@\"1.0.0\" line=2 direct=false dev=false traces=0"},
		"bun": {Request{Format: "bun", DefaultRegistry: true, Text: "\ufeff{/* c */\"lockfileVersion\":1,\"packages\":{\n\"a\": [\"a@1.0.0\", \"\", {},], // c\n},}"},
			"\"a\"@\"1.0.0\" line=2 direct=false dev=false traces=0"},
	} {
		if got := listed(t, scenario.request); got != scenario.want {
			t.Errorf("%s: got\n%s\nwant\n%s", name, got, scenario.want)
		}
	}
}

func TestUnreadableLockfilesAreErrorsNotEmptyLists(t *testing.T) {
	deepFlow := "packages:\n  a@1.0.0: " + strings.Repeat("{k: ", maxFlowDepth+2) + "1" + strings.Repeat("}", maxFlowDepth+2) + "\n"
	deepInstall := `{"lockfileVersion":3,"packages":{"` + strings.Repeat("a/", maxInstallDepth+1) + `a":{"dependencies":{"b":"1"}}}}`
	for name, request := range map[string]Request{
		"version":      {Format: "npm", Name: "package-lock.json", Text: `{"lockfileVersion":1,"packages":{}}`},
		"deep flow":    {Format: "pnpm", Text: deepFlow},
		"deep install": {Format: "npm", Text: deepInstall},
		"bun comment":  {Format: "bun", Text: "{/*"},
		"cargo":        {Format: "cargo", Text: ""},
		"format":       {Format: "other"},
		"size":         {Format: "yarn", Text: strings.Repeat(" ", maxLockfileBytes+1)},
	} {
		if result, err := Read(request); err == nil {
			t.Errorf("%s: read %d packages without an error", name, len(result.Packages))
		}
	}
	for _, text := range []string{"", "{", "\ufeff{}", `{} x`} {
		if result, err := Read(Request{Format: "npm", Text: text}); err != nil || !result.InvalidJSON {
			t.Errorf("%.20q: got %+v, %v", text, result, err)
		}
	}
}

// JavaScript's parser would accept this text, so the lockfile must not be called invalid JSON.
func TestLockfileNestedPastTheLimitIsNamed(t *testing.T) {
	const depth = 20_000
	for _, format := range []string{"npm", "deno"} {
		for _, text := range []string{strings.Repeat("[", depth), strings.Repeat("[", depth) + strings.Repeat("]", depth)} {
			result, err := Read(Request{Format: format, Name: "the.lock", Text: text})
			if err == nil || err.Error() != "the.lock is nested too deeply to read; its packages were not checked." {
				t.Errorf("%s: got invalid JSON %t, %v", format, result.InvalidJSON, err)
			}
		}
	}
}

func TestHostileLockfilesFinishSoon(t *testing.T) {
	jsretest.FinishesSoon(t, func() {
		_, _ = Read(Request{Format: "yarn", Text: "a@1" + jsretest.Hostile(",x") + ":\n"})
		_, _ = Read(Request{Format: "bun", Text: `{"a` + jsretest.Hostile(`\"`)})
		_, _ = Read(Request{Format: "pnpm", Text: jsretest.Hostile("'") + ":\n"})
	})
}

func TestNonStringVersionsAndNonObjectLockfiles(t *testing.T) {
	got := listed(t, Request{Format: "npm", Text: `{"lockfileVersion":3,"packages":{"node_modules/a":{"version":{"b":[1,null]}}}}`})
	if want := `{"b":[1,null]}`; !strings.Contains(got, want) {
		t.Errorf("got %s, want the version %s", got, want)
	}
	for _, format := range []string{"npm", "deno", "bun"} {
		for _, text := range []string{"null", "[]", "true", "1", `"x"`} {
			if _, err := Read(Request{Format: format, Text: text}); err == nil {
				t.Errorf("%s %s: no error", format, text)
			}
		}
	}
}

func TestResolvePathFollowsNodeOnThisPlatform(t *testing.T) {
	root := t.TempDir()
	for segment, want := range map[string]string{
		"":            root,
		"packages/a":  filepath.Join(root, "packages", "a"),
		"a/../b/./c/": filepath.Join(root, "b", "c"),
		"../sibling":  filepath.Join(filepath.Dir(root), "sibling"),
		filepath.ToSlash(filepath.Join(root, "x")): filepath.Join(root, "x"),
	} {
		if got := resolvePath(root, segment); got != want {
			t.Errorf("%q: got %q, want %q", segment, got, want)
		}
	}
	// A backslash is an ordinary character in a POSIX path and a separator on Windows.
	want := root + `/\name`
	if filepath.Separator == '\\' {
		want = filepath.VolumeName(root) + `\name`
	}
	if got := resolvePath(root, `\name`); got != want {
		t.Errorf("leading backslash: got %q, want %q", got, want)
	}
}
