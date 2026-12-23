package ormprisma

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSequelizePrimaryAttributeAdvice(t *testing.T) {
	const source = `import { Model } from "sequelize";
class Account extends Model {}
Account.init({
  id: { type: "uuid", primaryKey: true, unique: true },
}, { indexes: [{ name: "id_idx", unique: true, fields: ["id"] }] });
`
	for _, driver := range []string{"pg", "mysql2"} {
		project := testprogram.New(t, map[string]string{
			"account.ts":                        source,
			"node_modules/sequelize/index.d.ts": "export class Model { static init(attrs: object, opts: object): void }",
			"package.json":                      `{"dependencies":{"sequelize":"6","` + driver + `":"1"}}`,
		})
		file := project.File(t, "account.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		var reports []rule.Report
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == redundantIndexRuleID {
				reports = append(reports, report)
			}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				CheckIndexUsage(node, context)
			}
		})
		if len(reports) != 2 {
			t.Fatalf("%s: got %d reports", driver, len(reports))
		}
		for _, report := range reports {
			if driver == "pg" && !strings.Contains(report.Message, "id_idx") {
				if !strings.Contains(report.Message, "separate index") || strings.Contains(report.Message, "write cost") ||
					report.Details.String("suggestion") != "" || report.ContextualReason != "" {
					t.Errorf("unexpected inline advice: %s", report.Message)
				}
			} else if !strings.Contains(report.Message, "write cost") || !strings.Contains(report.Message, "sequelize.sync") {
				t.Errorf("%s: missing actionable advice: %s", driver, report.Message)
			}
		}
	}
}

func TestMigrationGeneratedTestDumpAdvice(t *testing.T) {
	const dump = "__tests__/migrations/sample.accounts-schema.sql"
	const header = "/*!40101 SET NAMES binary*/;\n"
	const table = "CREATE TABLE accounts (id int, UNIQUE KEY uq (id), PRIMARY KEY (id));"
	for _, example := range []struct {
		name, path, sql string
		contextual      bool
	}{
		{"generated fixture", dump, header + table, true},
		{"Windows fixture", dump, strings.ReplaceAll(header, "\n", "\r\n") + table, true},
		{"production dump", "migrations/sample.accounts-schema.sql", header + table, false},
		{"handwritten test", dump, table, false},
		{"numbered migration", "__tests__/migrations/001.sql", header + table, false},
		{"separate statement", dump, header + "CREATE TABLE accounts (id int PRIMARY KEY); CREATE UNIQUE INDEX uq ON accounts (id);", false},
		{"later table", dump, header + "CREATE TABLE items (sku int); " + table, false},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{example.path: example.sql})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			findings := migrationFindings(context, "/project", "mysql", nil)
			if len(findings) != 1 {
				t.Fatalf("expected one finding, got %d", len(findings))
			}
			finding := findings[0]
			if (finding.String("contextualReason") != "") != example.contextual {
				t.Fatalf("unexpected context at line %d: %q", finding.Line(), finding.String("contextualReason"))
			}
			if example.contextual {
				if finding.Line() != 2 || finding.String("suggestion") != "" || strings.Contains(finding.String("message"), "Drop") {
					t.Errorf("unexpected dump advice: %s", finding.String("message"))
				}
			} else if finding.String("suggestion") == "" {
				t.Fatal("missing migration advice")
			}
		})
	}
}
