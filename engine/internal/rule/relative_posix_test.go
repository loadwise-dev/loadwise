package rule

import (
	"strings"
	"testing"
)

// Preserve the previous implementation as the oracle and benchmark baseline.
func referenceRelativePosix(from string, to string) string {
	fromParts := referenceSplitPath(from)
	toParts := referenceSplitPath(to)
	caseInsensitive := len(from) > 1 && from[1] == ':'
	same := func(left string, right string) bool {
		if caseInsensitive {
			return strings.EqualFold(left, right)
		}
		return left == right
	}
	if caseInsensitive && (len(fromParts) == 0 || len(toParts) == 0 || !same(fromParts[0], toParts[0])) {
		return strings.ReplaceAll(to, "\\", "/")
	}
	shared := 0
	for shared < len(fromParts) && shared < len(toParts) && same(fromParts[shared], toParts[shared]) {
		shared++
	}
	parts := make([]string, 0, len(fromParts)-shared+len(toParts)-shared)
	for range fromParts[shared:] {
		parts = append(parts, "..")
	}
	parts = append(parts, toParts[shared:]...)
	return strings.Join(parts, "/")
}

func referenceSplitPath(path string) []string {
	var parts []string
	for _, part := range strings.FieldsFunc(path, func(character rune) bool { return character == '/' || character == '\\' }) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

func TestRelativePosixMatchesReference(t *testing.T) {
	paths := []string{
		"", "/", "//", "\\", "/\\/", ".", "..", "../..", "src", "src/", "src/index.ts",
		"/repo", "/repo/", "/repo//", "/repository", "/repo/src", "/repo/src/",
		"/repo//src//x", "/repo/src\\//x", "/repo/../src/./index.ts", "/repo/.../a",
		"C:", "C:/", "C:src", "C:\\Repo", "C:\\Repo\\", "C:\\Repo\\app\\main.ts",
		"C:/Repo", "C:/Repo\\app/main.ts", "c:/repo/APP", "D:\\OTHER\\\\x\\",
		"\\\\host\\share", "//host/share/a", "//HOST/share/a", "\\\\host\\share\\src\\",
		"C:/K", "C:/k/Foo", "C:/İ", "C:/i/foo", "/:", "/:/a", "/图", "/图/文",
	}
	for _, from := range paths {
		for _, to := range paths {
			want := referenceRelativePosix(from, to)
			if got := RelativePosix(from, to); got != want {
				t.Fatalf("RelativePosix(%q, %q) = %q, want %q", from, to, got, want)
			}
		}
	}
}

func BenchmarkRelativePosix(b *testing.B) {
	for _, sample := range []struct{ name, from, to string }{
		{"descendant", "C:/work/projects/store", "C:/work/projects/store/packages/backend/src/service.ts"},
		{"singleton", "/repo", "/repo/index.ts"},
		{"backslashes", "C:\\work\\store", "C:\\work\\store\\src\\service.ts"},
		{"mixed", "C:\\Work\\store", "c:/work/store/src/service.ts"},
		{"sibling", "/repo/packages/backend", "/repo/packages/shared/src/index.ts"},
	} {
		for _, version := range []struct {
			name     string
			relative func(string, string) string
		}{
			{"reference", referenceRelativePosix},
			{"candidate", RelativePosix},
		} {
			b.Run(sample.name+"/"+version.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					version.relative(sample.from, sample.to)
				}
			})
		}
	}
}
