package collectionscollection

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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
	const source = `
	declare const repo: { findMany(): Promise<string[]> };
	declare const extra: string[][];
	declare function select(inputs: unknown[]): string[][];
	async function read() {
		const [,rows,missing] = await Promise.all([1, repo.findMany()]);
		const [first] = await Promise.all([repo.findMany(), ...extra]);
		const [,shifted] = await Promise.all([...extra, repo.findMany()]);
		const [...rest] = await Promise.all([repo.findMany()]);
		const [selected] = select([repo.findMany()]);
		return [rows, missing, first, shifted, rest, selected];
	}
	async function custom(Promise: { all(inputs: unknown[]): string[][] }) {
		const [shadowed] = await Promise.all([repo.findMany()]);
		return [shadowed];
	}
	`
	project := testprogram.New(t, map[string]string{"lookups.ts": source})
	file := project.File(t, "lookups.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	for _, node := range tsx.Preorder(file) {
		if !ast.IsReturnStatement(node) {
			continue
		}
		for _, item := range node.Expression().Elements() {
			want := item.Text() == "rows" || item.Text() == "first"
			if got := isKnownDataSource(context, item, 0); got != want {
				t.Errorf("known source for %s = %t, want %t", item.Text(), got, want)
			}
		}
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

func TestFindCollectionEvidence(t *testing.T) {
	bounded := ormprisma.LoopDomain{Kind: "bounded", Reason: "bounded loop"}
	source := ormprisma.LoopDomain{Kind: "source", Provenance: collectionanalysis.CollectionProvenance{
		Source: collectionanalysis.CollectionSourceDatabase, Size: collectionanalysis.CollectionSizeLarge,
	}}
	unknown := ormprisma.LoopDomain{Kind: "other"}
	for _, example := range []struct {
		contextReason string
		domain        ormprisma.LoopDomain
		size          collectionanalysis.CollectionSize
		wantReason    string
		confirmed     bool
		sizeReads     int
	}{
		{childListReason, bounded, collectionanalysis.CollectionSizeLarge, childListReason, false, 0},
		{childListReason, source, collectionanalysis.CollectionSizeLarge, childListReason, true, 1},
		{"", bounded, collectionanalysis.CollectionSizeBounded, collectionanalysis.BOUNDED_COLLECTION_REASON, false, 1},
		{"", bounded, collectionanalysis.CollectionSizeUnknown, bounded.Reason, false, 1},
		{"", source, collectionanalysis.CollectionSizeLarge, "", true, 1},
		{"", source, collectionanalysis.CollectionSizeUnknown, "", false, 1},
		{"", source, collectionanalysis.CollectionSizeBounded, collectionanalysis.BOUNDED_COLLECTION_REASON, false, 1},
		{"", unknown, collectionanalysis.CollectionSizeLarge, "", false, 1},
	} {
		reads := 0
		reason, details := findCollectionEvidence(example.contextReason, example.domain, func() collectionanalysis.CollectionSize {
			reads++
			return example.size
		})
		confirmed := details != nil && details.String("confidence") == "confirmed"
		if reason != example.wantReason || confirmed != example.confirmed || reads != example.sizeReads {
			t.Errorf("%+v: got reason %q, confirmed %v, size reads %d", example, reason, confirmed, reads)
		}
	}
}

func TestFindDestructuredKeyIsManual(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"rows.find(({ id }) => id === item.id)", true},
		{"rows.findIndex(({ id: key }) => item.id === key)", true},
		{"rows.find(({ id }) => id === item.otherId)", false},
		{"rows.find(({ id }) => id === requested)", false},
		{"rows.find(({ id }) => other === item.id)", false},
		{"rows.find(({ id, name }) => id === item.id)", false},
		{"rows.find(({ id = next() }) => id === item.id)", false},
		{"rows.find(({ ...rest }) => rest.id === item.id)", false},
		{"rows.find((...{ length }) => length === item.id)", false},
		{"rows.find(({ [next()]: key }) => key === item.id)", false},
		{"rows.find(({ user: { id } }) => id === item.id)", false},
		{"rows.find(({ id } = fallback) => id === item.id)", false},
		{"rows.find(({ id }) => id == item.id)", false},
	} {
		call := parseLookupSource(example.source).Statements.Nodes[0].Expression()
		if got := findComparison(call) != nil; got != example.want {
			t.Errorf("%s matched %t, want %t", example.source, got, example.want)
		}
		if findKeySides(call) != nil {
			t.Errorf("unexpected index rewrite for %s", example.source)
		}
	}
}

func TestLookupFindKeySides(t *testing.T) {
	for _, example := range []struct{ source, path, probe string }{
		{"rows.find(𝒙 => 𝒙.info?.id === wanted)", ".info?.id", "wanted"},
		{"rows.find(item => (item).id === wanted)", ".id", "wanted"},
		{"rows.find(item => ((item).info) ?. id === wanted)", ".info?.id", "wanted"},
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
