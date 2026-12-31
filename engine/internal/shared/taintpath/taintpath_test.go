package taintpath

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestLiteralArgumentsAndConcatenationOrder(t *testing.T) {
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/test.ts", Path: "/test.ts"},
		`x.charCodeAt(index + 1); x.charCodeAt(0); "a" + "b" + "c" + "d";`, core.ScriptKindTS)
	statements := source.Statements.Nodes
	for index, expected := range []bool{false, true} {
		receiver := methodReceiver(statements[index].Expression(), "charCodeAt", []any{0})
		if (receiver != nil) != expected {
			t.Errorf("unexpected receiver for statement %d", index)
		}
	}
	pieces, ok := urlPieces(statements[2].Expression(), nil, func(node *ast.Node) *ast.Node { return node })
	if !ok || len(pieces) != 4 {
		t.Fatalf("unexpected pieces: %+v", pieces)
	}
	for index, piece := range pieces {
		if !piece.isText || piece.text != "abcd"[index:index+1] {
			t.Fatalf("wrong operand at %d: %+v", index, piece)
		}
	}
}

func TestOneLine(test *testing.T) {
	cases := []struct {
		name  string
		text  string
		limit int
		want  string
	}{
		{"collapses whitespace runs and trims", "  a \n b\t c  ", 80, "a b c"},
		{"keeps text at the limit", "abcdef", 6, "abcdef"},
		{"truncates with an ellipsis inside the limit", strings.Repeat("x", 100), 10, "xxxxxxx..."},
		{"counts UTF-16 units, not bytes", "héllo wörld", 8, "héllo..."},
	}
	for _, testCase := range cases {
		test.Run(testCase.name, func(test *testing.T) {
			if got := OneLine(testCase.text, testCase.limit); got != testCase.want {
				test.Fatalf("OneLine(%q, %d) = %q, want %q", testCase.text, testCase.limit, got, testCase.want)
			}
		})
	}
}

func TestBeginsLocalPath(test *testing.T) {
	cases := map[string]bool{
		"/path":         true,
		"/a":            true,
		"//host":        false,
		"/\\host":       false,
		"/":             false,
		"":              false,
		"path":          false,
		"/\t/evil.test": false,
	}
	for text, want := range cases {
		if got := BeginsLocalPath(text); got != want {
			test.Errorf("BeginsLocalPath(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestFixesUrlHost(test *testing.T) {
	cases := map[string]bool{
		"https://example.com/":    true,
		"https://example.com":     false,
		"https://":                false,
		"/a":                      true,
		"//evil.test":             false,
		"./callback?":             true,
		"?next=":                  true,
		"\x01//evil.test":         false,
		" https://example.com/x":  false,
		"original/":               true,
		"javascript:alert(1)":     false,
		"":                        false,
		"https://example.com?a=1": true,
	}
	for text, want := range cases {
		if got := FixesUrlHost(text); got != want {
			test.Errorf("FixesUrlHost(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestAppendedUrlPart(test *testing.T) {
	slash := "/files"
	query := "?next="
	other := "files"
	cases := []struct {
		name          string
		prefix        string
		textAfterBase *string
		want          AppendedUrlPart
	}{
		{"fixed origin leaves the path", "https://example.com/", nil, appendedUrlPartPath},
		{"partial host stays open", "https://exa", nil, appendedUrlPartHost},
		{"nothing known chooses the whole URL", "", nil, appendedUrlPartWhole},
		{"a slash after an unknown base starts the path", "", &slash, appendedUrlPartPath},
		{"a query after an unknown base starts the query", "", &query, appendedUrlPartPath},
		{"plain text after an unknown base fixes nothing", "", &other, appendedUrlPartWhole},
	}
	for _, testCase := range cases {
		test.Run(testCase.name, func(test *testing.T) {
			if got := appendedUrlPart(testCase.prefix, testCase.textAfterBase); got != testCase.want {
				test.Fatalf("appendedUrlPart(%q) = %q, want %q", testCase.prefix, got, testCase.want)
			}
		})
	}
}

func TestHasAllRegexMetacharacters(test *testing.T) {
	cases := map[string]bool{
		`/[.*+?^${}()|[\]\\]/g`:  true,
		`/[.*+?^${}()|[\]\\]/`:   false,
		`/[.*+?^${}()|[\]\\]/gy`: false,
		`/[^.*+?^${}()|[\]\\]/g`: false,
		`/[a-z.*+?^${}()|\\]/g`:  false,
		`/[.*+?^${}()|[\]]/g`:    false,
		`/[]/g`:                  false,
		`/x/g`:                   false,
	}
	for text, want := range cases {
		if got := hasAllRegexMetacharacters(text); got != want {
			test.Errorf("hasAllRegexMetacharacters(%s) = %v, want %v", text, got, want)
		}
	}
}

func TestIsRfc4515CharClass(test *testing.T) {
	cases := map[string]bool{
		`/[\\*()\0]/g`:         true,
		`/[\\*()\x00]/g`:       true,
		`/[\\*()\u0000]/g`:     true,
		`/[\\*()\u{0}]/gu`:     true,
		`/[\\*()\u{0}]/g`:      false,
		`/[\\*()\0]/`:          false,
		`/[\\*()]/g`:           false,
		`/[^\\*()\0]/g`:        false,
		`/[\\*(\0]/g`:          false,
		`/[\\*()\0&&a]/gv`:     false,
		`/[\\*()\01]/g`:        false,
		`/[\\*()\0]/gimsuvdyx`: false,
	}
	for text, want := range cases {
		if got := isRfc4515CharClass(text); got != want {
			test.Errorf("isRfc4515CharClass(%s) = %v, want %v", text, got, want)
		}
	}
}

func TestCallerHopLimit(test *testing.T) {
	cases := []struct {
		setting string
		want    int
	}{
		{"3", defaultCallerHops},
		{"4", extendedCallerHops},
	}
	for _, testCase := range cases {
		test.Setenv("LOADWISE_TAINT_CALL_HOPS", testCase.setting)
		if got := CallerHopLimit(); got != testCase.want {
			test.Errorf("CallerHopLimit() with %q = %d, want %d", testCase.setting, got, testCase.want)
		}
	}
	test.Setenv("LOADWISE_TAINT_CALL_HOPS", "5")
	defer func() {
		if recover() == nil {
			test.Error("CallerHopLimit() accepted 5")
		}
	}()
	CallerHopLimit()
}

func TestSourceAllows(test *testing.T) {
	cases := []struct {
		name      string
		source    string
		forbidden string
		allows    bool
		readable  bool
	}{
		{"closed class without shell syntax", "^[a-z0-9_]+$", shellSyntax, false, true},
		{"class with a space", "^[a-z ]+$", shellSyntax, true, true},
		{"unreadable escape", `^\p{L}+$`, shellSyntax, false, false},
		{"lookahead is skipped", "^(?!root$)[a-z]+$", shellSyntax, false, true},
		{"negated class is unreadable", "^[^a]+$", shellSyntax, false, false},
		{"literal forbidden character", "^a;b$", shellSyntax, true, true},
		{"quantifier braces are syntax", "^[a-z]{1,8}$", shellSyntax, false, true},
		{"range covering a forbidden character", "^[+--]+$", pathSyntax, false, true},
		{"class escape d", `^[\d]+$`, ldapFilterSyntax, false, true},
	}
	for _, testCase := range cases {
		test.Run(testCase.name, func(test *testing.T) {
			allows, readable := sourceAllows(testCase.source, testCase.forbidden)
			if allows != testCase.allows || readable != testCase.readable {
				test.Fatalf("sourceAllows(%q) = (%v, %v), want (%v, %v)", testCase.source, allows, readable, testCase.allows, testCase.readable)
			}
		})
	}
}

func TestMatchesNoDotSegment(test *testing.T) {
	cases := map[string]bool{
		"/^[a-z]+$/":   true,
		"/^[a-z.]+$/":  false,
		"/^[a-z.]+$/g": false,
		"/^[a-z]+$/gi": true,
		"/(/":          false,
	}
	for literal, want := range cases {
		if got := matchesNoDotSegment(literal); got != want {
			test.Errorf("matchesNoDotSegment(%s) = %v, want %v", literal, got, want)
		}
	}
}

func TestTaintLimitsCountEachNodeOnce(test *testing.T) {
	node := &ast.Node{}
	otherNode := &ast.Node{}
	first := &rule.Program{Scan: &rule.Scan{}}
	second := &rule.Program{Scan: &rule.Scan{}}
	// Both programs carry a nil compiler program, which the lookup tables cannot tell apart, so track one at a time.
	untrack := first.Track()
	RecordTaintLimit(nil, TaintLimitCallDepth, node)
	RecordTaintLimit(nil, TaintLimitCallDepth, node)
	RecordTaintLimit(nil, TaintLimitHelperSize, node)
	RecordTaintLimit(nil, TaintLimitCallSiteCap, otherNode)
	RecordTaintLimit(nil, TaintLimitCallSiteCap, node)
	untrack()
	untrack = second.Track()
	RecordTaintLimit(nil, TaintLimitCallDepth, node)
	untrack()

	want := TaintLimitTotals{CallDepth: 1, HelperSize: 1, CallSiteCap: 2}
	if totals, reached := ShardTaintTotals(ProgramTaintHits(first)); !reached || totals != want {
		test.Errorf("totals = %+v, want %+v", totals, want)
	}
	if totals, _ := ShardTaintTotals(ProgramTaintHits(first), ProgramTaintHits(second)); totals != want {
		test.Errorf("totals of two shards = %+v, want %+v", totals, want)
	}
}

func TestOnlyACompleteHostIsAFixedOrigin(test *testing.T) {
	if !startsWithFixedOrigin("https://app.example#") || startsWithFixedOrigin("https://app.example") {
		test.Error("a host is fixed only once something ends it")
	}
}
