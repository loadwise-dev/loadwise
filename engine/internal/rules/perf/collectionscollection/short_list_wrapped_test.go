package collectionscollection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestShortListCallersIncludeWrappedCalls(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"helpers.ts": `export function shortRows(ids: number[]) { return ids.length; }
			export function assertedRows(ids: number[]) { return ids.length; }
			export function mixedRows(ids: number[]) { return ids.length; }
			export function aliasedRows(ids: number[]) { return ids.length; }
			export function checkedRows(ids: number[]) { return ids.length; }
			export function groupedRows(ids: number[]) { return ids.length; }
			export function forwardedRows(ids: number[]) { return ids.length; }
			export function commentedRows(ids: number[]) { return ids.length; }`,
		"startup.ts": `import {shortRows, assertedRows, commentedRows, groupedRows, mixedRows, aliasedRows, checkedRows, forwardedRows} from "./helpers";
			forwardedRows!([1]);
			const count = shortRows!([1]) satisfies number;
			assertedRows([1]); commentedRows([1]); groupedRows!([1]); mixedRows!([1]); aliasedRows!([1]); checkedRows!([1]);`,
		"controller.ts": `import {assertedRows, commentedRows, groupedRows, mixedRows, aliasedRows, checkedRows, forwardedRows} from "./helpers";
			const api = { forwardedRows };
			type Loader = (ids: number[]) => number;
			export function handle(ids: number[]) {
				api.forwardedRows(ids);
				const run = aliasedRows!;
				run(ids);
				const checked = checkedRows satisfies Loader;
				checked(ids);
				assertedRows!(ids);
				commentedRows /* dynamic */ (ids);
				(mixedRows)(ids);
				(groupedRows /* trace */)(ids);
				const shortRows = (values: number[]) => values;
				shortRows!(ids);
			}`,
	})
	file := project.File(t, "helpers.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	for _, helper := range file.Statements.Nodes {
		name := helper.Name().Text()
		if got := hasShortListCallers(tsx.Parameters(helper)[0].Name(), context); got != (name == "shortRows") {
			t.Errorf("hasShortListCallers(%s) = %v", name, got)
		}
	}
}
