package jsre_test

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// Engine patterns that differ from the TypeScript text because the original takes quadratic time on a long text that
// does not match. Callers only test them, so both must answer alike.
func TestRewrittenPatternsAnswerAsTheOriginals(t *testing.T) {
	cases := []struct {
		flags, original, rewritten string
		pieces                     []string
		bait                       string
	}{
		{"i", `\bwhere\b[\s\S]*?\b(?:_?id|\w+Id|\w+_id)\s*=`, `\bwhere\b(?:(?!\bwhere\b)[\s\S])*?\b(?:_?id|\w+Id|\w+_id)\s*=`,
			[]string{"where", "id", "_id", "userId", "=", "x"}, ":where"},
		{"i", `\bwhere\b[\s\S]*\bor\b`, `\bwhere\b(?:(?!\bwhere\b)[\s\S])*\bor\b`, []string{"where", "or", "x"}, "where "},
		{"i", `\bwhere\b[\s\S]*\bid\s*=|\blimit\s+1\b`, `\bwhere\b(?:(?!\bwhere\b)[\s\S])*\bid\s*=|\blimit\s+1\b`,
			[]string{"where", "id", "=", "limit", "1", "x"}, " where"},
		{"i", `\b(?:insert\s+into|update)\b[\s\S]*\b(?:password|passwd|pwd)\b`,
			`\b(?:insert\s+into|update)\b(?:(?!\b(?:insert\s+into|update)\b)[\s\S])*\b(?:password|passwd|pwd)\b`,
			[]string{"insert", "into", "update", "password", "pwd", "x"}, ":update"},
		{"i", `\b\w*(?:rateLimit|throttl)\w*\s*\(`, `\b(?:(?!rateLimit|throttl)\w)*(?:rateLimit|throttl)(?=(\w*))\1\s*\(`,
			[]string{"rate", "Limit", "throttl", "e", "(", "é"}, "throttl"},
		{"", `^(?:ci-test|test|dummy|fake|mock)-(?:[a-z]{2,}-){2,}[a-z0-9]+(?:-[a-z0-9]+)*$`,
			`^(?:ci-test|test|dummy|fake|mock)-(?:[a-z]{2,}-){2}[a-z0-9]+(?:-[a-z0-9]+)*$`,
			[]string{"ci-", "test-", "mock", "ab", "c", "-", "1"}, "test-"},
		{"", `@author\b[^\n]*https?:\/\/`, `@author\b(?:(?!@author\b)[^\n])*https?:\/\/`,
			[]string{"@author", "http", "s", "://", "x"}, "@author"},
		{"", `Translation.*Plan$`, `Translation(?:(?!Translation).)*Plan$`, []string{"Translation", "Plan", "x"}, "TTranslation"},
	}
	random := rand.New(rand.NewPCG(13, 17))
	for _, testCase := range cases {
		original := jsre.MustCompile(testCase.original, testCase.flags)
		rewritten := jsre.CompiledPatterns()[testCase.flags+"/"+testCase.rewritten]
		if rewritten == nil {
			t.Errorf("the engine does not compile /%s/%s", testCase.rewritten, testCase.flags)
			continue
		}
		pieces := append(testCase.pieces, " ", "\n", "_", ".")
		matches := 0
		for range 20000 {
			var text strings.Builder
			for range random.IntN(9) {
				text.WriteString(pieces[random.IntN(len(pieces))])
			}
			want := original.Test(text.String())
			if got := rewritten.Test(text.String()); got != want {
				t.Fatalf("/%s on %q = %v, the original %v", testCase.rewritten, text.String(), got, want)
			}
			if want {
				matches++
			}
		}
		if matches == 0 {
			t.Errorf("/%s: no random text matched", testCase.original)
		}
		// About 100 KB; the originals need more than a minute.
		start := time.Now()
		jsre.MustCompilePredicate(testCase.original, testCase.rewritten, testCase.flags).Test(strings.Repeat(testCase.bait, 100_000/len(testCase.bait)) + "\x01")
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Errorf("/%s took %v", testCase.rewritten, elapsed)
		}
	}
}
