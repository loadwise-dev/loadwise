package collectionscollection

import (
	"strings"
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/parser"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func parseLookupSource(source string) *ast.SourceFile {
	const name = "/lookups.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
}

func TestLookupNames(t *testing.T) {
	for _, example := range []struct {
		test           func(string) bool
		valid, invalid string
	}{
		{smallConfigSuffixPattern.Test, "allowedOrigins", "allowedorigins"},
		{smallConfigSuffixPattern.Test, "providers", "myproviders"},
		{routeStrategiesPattern.Test, "strategiesForRoute", "otherStrategiesForRoute"},
		{settingKeyPattern.Test, "CONFIG_2", "_CONFIG"},
		{settingKeyPattern.Test, "A", "Config"},
		{configServicePattern.Test, "app.ConfigurationService", "ConfigService2"},
		{previousFilterPattern.Test, "previous", "previousState"},
		{nextFilterPattern.Test, "current", "Current"},
	} {
		if !example.test(example.valid) || example.test(example.invalid) {
			t.Errorf("expected match for %q only, rejected case %q", example.valid, example.invalid)
		}
	}
}

func TestLookupSmallConstants(t *testing.T) {
	for _, example := range []struct {
		source string
		small  bool
	}{
		{"[" + strings.Repeat("1,", 32) + "]", true},
		{"[" + strings.Repeat("1,", 33) + "]", false},
		{"[...items]", false},
		{"[]", true},
	} {
		value := parseLookupSource(example.source).Statements.Nodes[0].Expression()
		if got := isSmallConstantCollection(nil, value, 0); got != example.small {
			t.Errorf("%s got %t", example.source, got)
		}
	}
}

func TestLookupFallbackAndReceiver(t *testing.T) {
	for _, example := range []struct{ source, name string }{
		{"(state?.steps ?? [])", "steps"},
		{"(state.roles || [] as const)", "roles"},
		{"(rows ?? [item])", ""},
		{"(rows && [])", ""},
		{"(rows as readonly string[])", "rows"},
	} {
		expression := parseLookupSource(example.source).Statements.Nodes[0].Expression()
		if name, ok := receiverName(emptyFallback(expression)); name != example.name || ok != (example.name != "") {
			t.Errorf("%s returned %q, %t", example.source, name, ok)
		}
	}
}

func TestLookupAbsence(t *testing.T) {
	for _, example := range []struct {
		source string
		absent bool
	}{
		{"items.indexOf(value) === -1", true},
		{"items.indexOf(value) < 0", true},
		{"items.indexOf(value) !== -1", false},
		{"-1 === items.indexOf(value)", false},
	} {
		file := parseLookupSource(example.source)
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && testsAbsence(node) != example.absent {
				t.Errorf("unexpected negation for %s", example.source)
			}
		}
	}
}

func TestLookupAwaitedMemberIndex(t *testing.T) {
	file := parseLookupSource("const [,rows,missing] = await Promise.all([first, second])")
	checked := 0
	for _, node := range tsx.Preorder(file) {
		if !ast.IsBindingElement(node) || node.Name() == nil {
			continue
		}
		got := isAwaitedAllMember(node, func(source *ast.Node) bool { return source.Text() == "second" })
		if got != (node.Name().Text() == "rows") {
			t.Errorf("incorrect promise for %s", node.Name().Text())
		}
		checked++
	}
	if checked != 2 {
		t.Errorf("checked %d bindings", checked)
	}
}

func TestLookupDetailsKeyOrder(t *testing.T) {
	object := findLookupObject(&model.FindLookupFacts{KeyType: "number", NumericKey: true})
	encoded, err := object.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `{"keyType":"number","inferKey":false,"numericKey":true,"eager":false}` {
		t.Errorf("unexpected details %s", encoded)
	}
}

func TestLookupFindKeySides(t *testing.T) {
	for _, example := range []struct{ source, path, probe string }{
		{"rows.find(𝒙 => 𝒙.info?.id === wanted)", ".info?.id", "wanted"},
		{"rows.find(item => { return probe.id === item.key })", ".key", "probe.id"},
		{"rows.find(item => item.left === item.right)", ".left", "item.right"},
		{"rows.find(item => item.id == probe)", "", ""},
		{"rows.find(async item => item.id === probe)", "", ""},
		{"rows.find(item => item['id'] === probe)", "", ""},
	} {
		file := parseLookupSource(example.source)
		call := file.Statements.Nodes[0].Expression()
		sides := findKeySides(call)
		if example.path == "" {
			if sides != nil {
				t.Errorf("unexpected lookup for %s", example.source)
			}
			continue
		}
		if sides == nil || sides.Path != example.path || tsx.Text(file, sides.Probe) != example.probe {
			t.Errorf("expected key %q and probe %q for %s, got %+v", example.path, example.probe, example.source, sides)
		}
	}
}
