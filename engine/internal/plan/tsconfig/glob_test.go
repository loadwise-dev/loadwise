package tsconfig

import (
	"strings"
	"testing"
)

func TestIncludeBasePathWithWindowsSeparators(t *testing.T) {
	for pattern, want := range map[string]string{
		`C:\project\src\*.ts`:     "C:/project/src",
		`\\server\share\src\?.ts`: "//server/share/src",
		`*.ts`:                    "",
	} {
		if got := includeBasePath(pattern); got != want {
			t.Errorf("includeBasePath(%q) = %q, want %q", pattern, got, want)
		}
	}
}

func TestWildcardUsesTypeScriptCodeUnits(t *testing.T) {
	host := tree(emptyFiles("a.ts", "ab.ts", "中.ts", "😀.ts", "😀/a.ts", "😀/😀.ts"), nil)
	selectFiles := func(include, exclude string) []string {
		var excludes []string
		if exclude != "" {
			excludes = []string{exclude}
		}
		return readDirectory(host, "/project", []string{".ts"}, excludes, []string{include})
	}
	assertFiles(t, selectFiles("?.ts", ""), "a.ts", "中.ts")
	assertFiles(t, selectFiles("??.ts", ""), "ab.ts", "😀.ts")
	assertFiles(t, selectFiles("??/?.ts", ""), "😀/a.ts")
	assertFiles(t, selectFiles("**/😀*.ts", ""), "😀.ts", "😀/😀.ts")
	assertFiles(t, selectFiles("**/*", "**/?.ts"), "ab.ts", "😀.ts", "😀/😀.ts")

	// JavaScript's non-Unicode regular expressions never fold the two halves of a Deseret letter together.
	literal := compileWildcards([]string{"𐐏.ts"}, "/project", usageFiles, false)
	if !literal.matchPath("/project/𐐏.TS") || literal.matchPath("/project/𐐷.ts") {
		t.Fatal("case-insensitive matching should fold the ASCII extension only")
	}
}

func TestWildcardCodeUnitsOnUNCPaths(t *testing.T) {
	const root = "//server/share/project"
	set := compileWildcards([]string{"😀/??.ts"}, root, usageFiles, false)
	if !set.matchPath(root+"/😀/😀.ts") || set.matchPath(root+"/😀/a.ts") || set.matchPath(root+"/😁/ab.ts") {
		t.Fatal("network paths should match both units of each emoji")
	}
	directories := compileWildcards([]string{"😀/𐐏*.ts"}, root, usageDirectories, false)
	if !directories.matchPath(root+"/😀/𐐏.ts") || directories.matchPath(root+"/😀/😀.ts") {
		t.Fatal("different supplementary characters in one pattern must remain distinct")
	}
}

func TestWildcardConsecutiveRecursiveSegments(t *testing.T) {
	host := tree(emptyFiles("a.ts", "lib/a.ts", "lib/nested/a.ts", "lib/.hidden/a.ts", "lib/node_modules/a.ts"), nil)
	assertFiles(t, readDirectory(host, "/project", []string{".ts"}, nil, []string{"**/**/a.ts"}),
		"a.ts", "lib/a.ts", "lib/nested/a.ts")
}

func TestWildcardLeadingStarWithOtherStars(t *testing.T) {
	host := tree(emptyFiles("a.spec.ts", "a.spec.min.js", "a.spec.spec.ts", ".a.spec.ts", ".spec.ts", "a.ts"), nil)
	assertFiles(t, readDirectory(host, "/project", []string{".ts", ".js"}, nil, []string{"*.spec.*"}),
		".spec.ts", "a.spec.min.js", "a.spec.spec.ts", "a.spec.ts")
}

func TestWildcardMinifiedSuffixAndFixedTokens(t *testing.T) {
	host := tree(emptyFiles("a1.spec.js", "a2.spec.min.js", "a2.min.js", "a3.spec.js", ".a3.spec.js"), nil)
	assertFiles(t, readDirectory(host, "/project", []string{".js"}, nil, []string{"?*.s?ec*.js"}),
		"a1.spec.js", "a3.spec.js")
	assertFiles(t, readDirectory(host, "/project", []string{".js"}, []string{"a*.spec.*"}, []string{"*.min.js"}),
		"a2.min.js")
}

func BenchmarkWildcardChild(b *testing.B) {
	const base = "/home/runner/work/project/packages/workspace/component/src"
	for _, example := range []struct{ name, pattern, file string }{
		{"recursive", "**/*.ts", "customer-details.component.ts"},
		{"multiStar", "**/*.spec.*", "customer-details.component.ts"},
		{"multiStarMatch", "**/*.spec.*", "customer-details.component.spec.ts"},
		{"longMultiStar", "**/*.spec.*", strings.Repeat("component-", 20) + "view.ts"},
		{"question", "**/??.ts", "ab.ts"},
	} {
		b.Run(example.name, func(b *testing.B) {
			set := compileWildcards([]string{example.pattern}, base, usageFiles, false)
			state := set.start(base)
			b.ReportAllocs()
			for b.Loop() {
				set.matchesChild(state, example.file, true)
			}
		})
	}
}
