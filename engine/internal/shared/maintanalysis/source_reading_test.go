package maintanalysis

import (
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseForReading(name, text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name}, text, core.GetScriptKindFromFileName(name))
}

func TestTextMarksAgreeWithSearchingForEachWord(t *testing.T) {
	contains := func(words ...string) func(string) bool {
		return func(text string) bool {
			return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(text, word) })
		}
	}
	questions := map[TextMarks]func(string) bool{
		MarkQuotedFolder: contains("/'", `/"`, "/`"), MarkStaticCall: contains("static("),
		MarkThen: contains("then"), MarkPromise: contains("Promise"), MarkVar: contains("var"), MarkArguments: contains("arguments"),
		MarkDeprecatedMember: contains("parse", "exists", "createCipher", "createDecipher", "rmdir"), MarkBuffer: contains("Buffer"),
		MarkEslint: contains("eslint-"), MarkOxlint: contains("oxlint-"),
		MarkImport:           contains("import"),
		MarkTsDirective:      contains("@ts-ignore", "@ts-expect-error", "@ts-nocheck"),
		MarkFocusedTest:      jsre.MustCompile(`\b(?:only|fit|fdescribe)\b`, "").Test,
		MarkWideWord:         jsre.MustCompile(`\b(?:any|Function|Object)\b`, "").Test,
		MarkUnknownOrAny:     jsre.MustCompile(`\b(?:unknown|any)\b`, "").Test,
		MarkAs:               jsre.MustCompile(`\bas\b`, "").Test,
		MarkCallbackModule:   jsre.MustCompile("['\"`](?:node:)?(?:fs|dns|crypto|zlib)['\"`]", "").Test,
		MarkDeprecatedModule: jsre.MustCompile("['\"`](?:node:)?(?:punycode|domain)['\"`]", "").Test,
	}
	pieces := []string{"then", "Promise", "var", "arguments", "parse", "exists", "create", "Cipher", "Decipher", "rmdir", "Buffer",
		"eslint-", "oxlint-", "console", "require", "import", "@ts-", "ignore", "expect-error", "nocheck", "only", "fit", "fdescribe",
		"any", "Function", "Object", "unknown", "as", "fs", "dns", "crypto", "zlib", "punycode", "domain", "node:", "'", "\"", "`",
		"static", "(", "/", "x", "_", "1", " ", "\n", "\u00e9", "\xff"}
	random := rand.New(rand.NewPCG(7, 8))
	for range 60000 {
		var text strings.Builder
		for range random.IntN(6) {
			text.WriteString(pieces[random.IntN(len(pieces))])
		}
		marks := TextMarksOf(text.String())
		for mark, answers := range questions {
			if want := answers(text.String()); marks.Has(mark) != want {
				t.Fatalf("mark %#x of %q is %v, searching says %v", uint64(mark), text.String(), marks.Has(mark), want)
			}
		}
	}
}

func TestEachNodeVisitsWhatWalkNodesDoes(t *testing.T) {
	sources := map[string]string{
		"/p/walk.tsx": "import a from 'a';\nexport const Box = (props: Props) => <div id={props.id}>{a(`x${1}y`) as any}</div>;\n",
		"/p/walk.js":  "/** @param {string} id */\nmodule.exports = function load(id) { return /** @type {any} */ (require(id)); };\n",
	}
	wanted := KindsOf(ast.KindIdentifier, ast.KindCallExpression, ast.KindTemplateTail)
	reading := &SourceReading{}
	for name, text := range sources {
		source := parseForReading(name, text)
		var every, some []*ast.Node
		WalkNodes(source.AsNode(), func(node *ast.Node) {
			every = append(every, node)
			if wanted[node.Kind] {
				some = append(some, node)
			}
		})
		// The second file reuses the lists of the first.
		reading.Release()
		reading.Source = source
		for _, check := range []struct {
			kinds *Kinds
			want  []*ast.Node
		}{{wanted, some}, {EveryKind(), every}} {
			var got []*ast.Node
			reading.EachNode(check.kinds, func(node *ast.Node) { got = append(got, node) })
			if len(got) == 0 || !slices.Equal(got, check.want) {
				t.Fatalf("%s: visited %d nodes, WalkNodes visits %d", name, len(got), len(check.want))
			}
		}
		if reading.Mentions(MarkImport) != strings.Contains(text, "import") {
			t.Fatalf("%s: the reading kept the words of another file", name)
		}
	}
}

func BenchmarkTextMarks(b *testing.B) {
	text := strings.Repeat("export const total = items.reduce((sum, item) => sum + item.price, 0); // plain code\n", 2000)
	b.SetBytes(int64(len(text)))
	for b.Loop() {
		TextMarksOf(text)
	}
}
