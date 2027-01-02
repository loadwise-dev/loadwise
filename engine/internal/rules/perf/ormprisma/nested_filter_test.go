package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestNestedFilterExistence(t *testing.T) {
	const types = "type Item = { kind: string }; type Group = { items: Item[] }; "
	const head = "export function check(groups: Group[]) { return groups.some(group => "
	const test = "group.items.filter(item => item.kind === 'special').length > 0"
	const tail = "); }"
	const method = "check() { return this.source.groups.some(group => { return (" + test + "); }); } }"
	const mapped = "export function list(rows: Item[], entries: Item[]) { return rows.map(row => "
	const match = "entries.filter(entry => entry.kind === row.kind).length > 0"
	const tagged = `enum Status { Active }
		type Entry = { status: Status; kind: string };
		declare function transform(rows: Item[]): Item[];
		export function list({ entries, rows }: { entries: Entry[]; rows: Item[] }) {
			return transform(rows).map(row => {
				const exists = entries.filter(entry =>
					(entry.status === Status.Active && entry.kind === row.kind) || row.kind === 'all'
				).length > 0;
				return { row, exists };
			});
		}`
	cases := []struct {
		name, source        string
		reported, confirmed bool
	}{
		{"direct", head + test + tail, true, true},
		{"mapped", mapped + match + tail, true, true},
		{"tagged", tagged, true, true},
		{"guardedMap", mapped + "{ if (!row.kind) return false; const ok = " + match + "; return ok; }" + tail, true, false},
		{"boundedMap", mapped + match + tail + " list([{ kind: 'one' }], []);", true, false},
		{"constantMap", mapped + "entries.filter(entry => entry.kind === 'fixed').length > 0" + tail, true, false},
		{"shadowMap", mapped + "entries.filter(row => row.kind === row.kind).length > 0" + tail, true, false},
		{"effectMap", "declare function audit(): boolean; " + mapped + "entries.filter(entry => entry.kind === row.kind || audit()).length > 0" + tail, false, false},
		{"getterMap", "class Row { get kind() { return 'x' } } export function list(rows: Row[], entries: Item[]) { return rows.map(row => " + match + tail, false, false},
		{"fields", "class Bucket { items: Item[] = [] } class Source { groups: Bucket[] = [] } export class View { source: Source; " + method, true, true},
		{"fixedField", "class Source { groups: Group[] = [{ items: [] }] } export class View { source: Source; " + method, true, false},
		{"sourceInput", "export class View { source: { groups: Group[] }; " + method, true, true},
		{"fixedSource", "export class View { source: { groups: Group[] } = { groups: [{ items: [] }] }; " + method, true, false},
		{"single", "export function check(group: Group) { return " + test + "; }", true, false},
		{"guard", head + "group.items.length < 5 && " + test + tail, true, false},
		{"fixedOuter", "export function check(groups: [Group]) { return groups.some(group => " + test + tail, true, false},
		{"fixedCaller", head + test + tail + " check([{ items: [] }]);", true, false},
		{"mixedCallers", head + test + tail + " declare const incoming: Group[]; check([{ items: [] }]); check(incoming);", true, true},
		{"fixedLocalCaller", "export {}; function check(groups: Group[]) { return groups.some(group => " + test + tail + " check([{ items: [] }]);", true, false},
		{"reassigned", "export function check(groups: Group[]) { groups = []; return groups.some(group => " + test + tail, true, false},
		{"fixedChild", "export function check(groups: { items: [Item] }[]) { return groups.some(group => " + test + tail, true, false},
		{"custom", "export function check(groups: { some(f: (group: Group) => boolean): boolean }) { return groups.some(group => " + test + tail, true, false},
		{"effect", "declare function audit(item: Item): boolean; " + head + "group.items.filter(item => audit(item)).length > 0" + tail, false, false},
		{"getter", "class Row { get kind() { return 'special' } } export function check(groups: { items: Row[] }[]) { return groups.some(group => " + test + tail, false, false},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		files[sample.name+".ts"] = types + sample.source
	}
	project := testprogram.New(t, files)
	for _, proofOnly := range []bool{false, true} {
		for _, sample := range cases {
			file := project.File(t, sample.name+".ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{filterExistenceRule: proofOnly}
			reported, confirmed := false, false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				reported = report.RuleID == filterExistenceRule
				confirmed = report.Details != nil && report.Details.String("confidence") == "confirmed" &&
					report.Details.String("confidenceReason") == evidence.NestedFilter
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "filter" {
					CheckFilterExistence(node, context, collections.SyncCallback(tsx.Arguments(node)[0]))
				}
			})
			want := sample.reported && (!proofOnly || sample.confirmed)
			if reported != want || confirmed != sample.confirmed {
				t.Errorf("%s proofOnly=%t: got reported=%t confirmed=%t, want %t %t", sample.name, proofOnly, reported, confirmed, want, sample.confirmed)
			}
		}
	}
}
