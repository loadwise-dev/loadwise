package system

import (
	"strings"
	"testing"
)

func TestGlobMatchersReadNestedBracesAndRouteFoldersLiterally(t *testing.T) {
	for _, test := range []struct {
		pattern, file string
		want          bool
	}{
		{"{src,{unit,integration}}/**", "src/a.ts", true},
		{"{src,{unit,integration}}/**", "unit/a.ts", true},
		{"{src,{unit,integration}}/**", "integration/a.ts", true},
		{"{src,{unit,integration}}/**", "other/a.ts", false},
		{"{src,tests}/**", "tests/a.ts", true},
		{"{src,tests}/**", "docs/a.ts", false},
		{"app/[id]", "app/[id]/page.tsx", true},
		{"app/[id]", "app/i/page.tsx", false},
		{"a", "a\n", false},
		{"generated", "generated/a.ts", true},
		{"generated", "generated-a.ts", false},
	} {
		if got := CreateGlobMatcher([]string{test.pattern})(test.file); got != test.want {
			t.Errorf("%q on %q: got %t", test.pattern, test.file, got)
		}
	}
}

func TestAnchoredWildcardsAndBraceAlternativesPruneUnreachableSubtrees(t *testing.T) {
	ignoring := func(pattern, include string) func(string, bool) bool {
		return CreateIgnoreMatcher([]IgnorePattern{{Pattern: pattern}, {Include: include, IsInclude: true}})
	}
	match := ignoring("generated", "*/reviewed/**")
	if match("generated", true) || !match("generated/other", true) || match("generated/reviewed/file.ts", false) {
		t.Error("the anchored exception is not the only subtree kept")
	}
	if !ignoring("archive", "{snapshots,review}/kept/*.ts")("archive", true) {
		t.Error("an unrelated alternative keeps the subtree")
	}
	spanning := ignoring("archive", "{archive/review,src}/keep.ts")
	if spanning("archive", true) || spanning("archive/review/keep.ts", false) {
		t.Error("an alternative spanning a slash is pruned")
	}
}

func TestAnIgnoreOfManyWildcardsMatchesALongPath(t *testing.T) {
	pattern := strings.Repeat("*a", 8) + "b"
	match := CreateIgnoreMatcher([]IgnorePattern{{Pattern: pattern}, {Include: "kept/*", IsInclude: true}})
	path := strings.Repeat("a", 12_800)
	for range 20 {
		if match(path, false) {
			t.Fatal("a near miss matched")
		}
	}
	if !match(path+"b", false) {
		t.Error("the match is missed")
	}
}
