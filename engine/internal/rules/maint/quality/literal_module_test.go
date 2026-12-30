package quality

import (
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestLargeModuleLiteralData(t *testing.T) {
	var entries strings.Builder
	for index := range DefaultLimits.LargeModuleLines {
		entries.WriteString("key" + strconv.Itoa(index) + ": 'value',\n")
	}
	table := "{\n" + entries.String() + "}\n"
	labels := "const labels = " + table
	custom := &model.AnalysisLimits{SizeLimits: DefaultLimits}
	custom.LargeModuleLines--
	tests := []struct {
		name       string
		source     string
		limits     *model.AnalysisLimits
		contextual bool
	}{
		{"dictionaries", labels + "const other = {ok:'yes'}; const bundle = { labels, other }; export default bundle", nil, true},
		{"styles", "export const styles = { header: " + table + ", body: { opacity: 0.7, font: ['serif'] } } as const", nil, true},
		{"table", "export default [" + table + ", {enabled:true, disabled:null}]", nil, true},
		{"custom threshold", "export default " + table, custom, false},
		{"call", labels + "export default {labels, make: getLabels()}", nil, false},
		{"callback", labels + "export default {labels, convert: value => value}", nil, false},
		{"unknown shorthand", labels + "export default {labels, external}", nil, false},
		{"computed", labels + "export default {labels, [getName()]: false}", nil, false},
		{"side effect", labels + "register(labels); export default labels", nil, false},
		{"mutable", "let labels = " + table + "export default labels", nil, false},
		{"mixed", labels + "export default labels; export function load() { return labels }", nil, false},
		{"independent exports", "export " + labels + "export const other = {ok: true}", nil, false},
		{"unused dictionary", labels + "export default {ok: true}", nil, false},
		{"dynamic style", "export default { title: { color: palette.accent }, body: " + table + "}", nil, false},
		{"spread", labels + "export default {...labels, ...foreign}", nil, false},
		{"multiple imports", "import { english, spanish } from './translations';\n" + labels + "export default {...english, ...spanish, labels}", nil, true},
		{"unknown second spread", "import { english } from './translations';\n" + labels + "export default {...english, ...unknown, labels}", nil, false},
	}
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			file := parseTypeScript(test.source, "/project/src/data.ts")
			findings := CheckSizeLimits(fileSystem, file, "src/data.ts", test.limits, nil)
			if len(findings) != 1 || findings[0].RuleID() != "large-module" {
				t.Fatalf("expected one large-module finding, got %v", findings)
			}
			if reason := findings[0].String("contextualReason"); (reason != "") != test.contextual {
				t.Errorf("reason %q, want contextual %v", reason, test.contextual)
			}
		})
	}
}

func TestLiteralTableKeepsMigrationRules(t *testing.T) {
	file := parseTypeScript("const rows = [{id: 1, flags: [true, null]}].map(encode); const dynamic = [{id}]", "/project/migrations/data.ts")
	statements := file.Statements.Nodes
	rows := statements[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	dynamic := statements[1].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	if literalRows(rows.Initializer()) == nil || literalRows(dynamic.Initializer()) != nil {
		t.Fatal("migration rows must accept literal input to map and reject unbound shorthand")
	}
}
