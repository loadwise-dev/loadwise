package orm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// Expected values come from running the TypeScript functions in node.
func TestRejectDuplicateKeys(t *testing.T) {
	cases := []struct {
		contents string
		expected string
	}{
		{`{"a":1,"a":2}`, "Duplicate config key at character 8."},
		{`{"a":{"a":1},"b":[{"a":1}]}`, ""},
		{`{"é":1, "é":2}`, "Duplicate config key at character 9."},
		{`{"é":{"x":"{"},"b":1,"b":2}`, "Duplicate config key at character 22."},
		{`["a","a"]`, ""},
		{`{"a\"":1,"a\"":2}`, "Duplicate config key at character 10."},
		{`{"a":"x:","b":"y"}`, ""},
		{`{"\u0061":1,"a":2}`, "Duplicate config key at character 13."},
		// Characters outside the basic plane count as two UTF-16 units.
		{`{"😀":1,"😀":2}`, "Duplicate config key at character 9."},
	}
	for _, testCase := range cases {
		err := RejectDuplicateKeys(testCase.contents, "config key")
		actual := ""
		if err != nil {
			actual = err.Error()
		}
		if actual != testCase.expected {
			t.Errorf("RejectDuplicateKeys(%q) = %q, want %q", testCase.contents, actual, testCase.expected)
		}
	}
}

func TestNamesPaging(t *testing.T) {
	cases := map[string]bool{
		"page": true, "pageSize": true, "homepage": false, "firstName": false, "first": true, "Size": true,
		"PAGE_SIZE": true, "maxLimit": true, "XMLPage": false, "a1Take": true, "_skip": true, "take2": false,
		"$cursor": true, "pagé": false, "offsetBy": true, "SIZE": true, "sizes": false,
	}
	for name, expected := range cases {
		if actual := namesPaging(name); actual != expected {
			t.Errorf("namesPaging(%q) = %v, want %v", name, actual, expected)
		}
	}
}

func TestUtf8Text(t *testing.T) {
	cases := []struct {
		contents []byte
		expected string
	}{
		{[]byte("plain"), "plain"},
		// A truncated three-byte sequence is one maximal invalid subsequence.
		{[]byte{'a', 0xE2, 0x82, 'b'}, "a\uFFFDb"},
		{[]byte{0xFF, 0xFE}, "\uFFFD\uFFFD"},
		{[]byte{0xED, 0xA0, 0x80}, "\uFFFD\uFFFD\uFFFD"},
		{[]byte{0xF0, 0x9F, 0x98}, "\uFFFD"},
		{[]byte{0xEF, 0xBB, 0xBF, 'x'}, "\uFEFFx"},
	}
	for _, testCase := range cases {
		if actual := utf8Text(testCase.contents); actual != testCase.expected {
			t.Errorf("utf8Text(%v) = %q, want %q", testCase.contents, actual, testCase.expected)
		}
	}
}

func TestCountsWithStandalone(t *testing.T) {
	scanned, coverage := CountsWithStandalone(5, &model.StandaloneCoverage{})
	if scanned != 5 || coverage != nil {
		t.Errorf("empty coverage = (%d, %v), want (5, nil)", scanned, coverage)
	}
	scanned, coverage = CountsWithStandalone(5, &model.StandaloneCoverage{Checked: 2, Excluded: 1})
	if scanned != 7 || coverage == nil || coverage.Excluded != 1 {
		t.Errorf("checked coverage = (%d, %v), want (7, kept)", scanned, coverage)
	}
	scanned, coverage = CountsWithStandalone(5, &model.StandaloneCoverage{Skipped: 1})
	if scanned != 5 || coverage == nil {
		t.Errorf("skipped-only coverage = (%d, %v), want (5, kept)", scanned, coverage)
	}
}

// parseFunction parses one function declaration and returns it.
func parseFunction(t *testing.T, source string) *ast.Node {
	t.Helper()
	options := ast.SourceFileParseOptions{FileName: "/test.ts", Path: tspath.ToPath("/test.ts", "/", false)}
	file := parser.ParseSourceFile(options, source, core.ScriptKindTS)
	return file.Statements.Nodes[0]
}

func TestAcceptsPaging(t *testing.T) {
	cases := map[string]bool{
		"function f(page: number) {}":                        true,
		"function f(options: PageOptions) {}":                false,
		"function f({ cursor }: Query) {}":                   true,
		"function f({ filter: { take } }: Query) {}":         true,
		"function f([, limit]: number[]) {}":                 true,
		"function f({ pageSize: size2 }: Query) {}":          true,
		"function f(homepage: string, firstName: string) {}": false,
		"function f({ offset: value }: Query) {}":            true,
		"function f() {}":                                    false,
	}
	for source, expected := range cases {
		if actual := acceptsPaging(parseFunction(t, source)); actual != expected {
			t.Errorf("acceptsPaging(%q) = %v, want %v", source, actual, expected)
		}
	}
}
