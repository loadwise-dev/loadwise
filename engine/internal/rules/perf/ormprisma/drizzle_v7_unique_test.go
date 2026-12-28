package ormprisma

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func drizzleSchemaFindings(t *testing.T, files map[string]string) []rule.Report {
	t.Helper()
	project := testprogram.New(t, files)
	file := project.File(t, "src/db/schema/schema.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reports []rule.Report
	context.Reporter = func(context *rule.Context, report rule.Report) {
		if report.RuleID == redundantIndexRuleID {
			f := rule.NewFinding("src/db/schema/schema.ts", 1, 1, report.RuleID, report.Message)
			if report.ContextualReason != "" {
				f.Set("contextualReason", report.ContextualReason)
			}
			context.Emit(f)
			reports = append(reports, report)
		}
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			CheckIndexUsage(node, context)
		}
	}
	for i := range reports {
		if i < len(context.Findings()) {
			reports[i].ContextualReason = context.Findings()[i].String("contextualReason")
		}
	}
	return reports
}

func TestDrizzleV7SnapshotSingleUniqueIndex(t *testing.T) {
	const schemaTS = `import { integer, sqliteTable, text, uniqueIndex } from "drizzle-orm/sqlite-core";
export const records = sqliteTable("records", {
  id: integer().primaryKey(),
  uid: text({ length: 30 }).notNull().unique(),
}, (table) => [
  uniqueIndex("record_uid_idx").on(table.uid),
]);
`
	const sqlitePkg = `{"dependencies":{"drizzle-orm":"1.0.0-rc.5","better-sqlite3":"11.0.0"}}`
	const snapshotOnlyIndex = `{
  "version": "7",
  "dialect": "sqlite",
  "id": "b",
  "prevIds": ["a"],
  "ddl": [
    {"name": "records", "entityType": "tables"},
    {"name": "uid", "table": "records", "type": "text(30)", "notNull": true, "entityType": "columns"},
    {"name": "record_uid_idx", "table": "records", "isUnique": true, "columns": [{"value": "uid", "isExpression": false}], "entityType": "indexes"}
  ]
}`
	const snapshotWithBoth = `{
  "version": "7",
  "dialect": "sqlite",
  "id": "b",
  "prevIds": ["a"],
  "ddl": [
    {"name": "records", "entityType": "tables"},
    {"name": "uid", "table": "records", "type": "text(30)", "notNull": true, "entityType": "columns"},
    {"name": "records_uid_unique", "table": "records", "columns": ["uid"], "entityType": "uniques"},
    {"name": "record_uid_idx", "table": "records", "isUnique": true, "columns": [{"value": "uid", "isExpression": false}], "entityType": "indexes"}
  ]
}`
	const snapshotWithOtherUniqueIndex = `{
  "version": "7",
  "dialect": "sqlite",
  "id": "b",
  "prevIds": ["a"],
  "ddl": [
    {"name": "records", "entityType": "tables"},
    {"name": "uid", "table": "records", "type": "text(30)", "notNull": true, "entityType": "columns"},
    {"name": "record_uid_alt_idx", "table": "records", "isUnique": true, "columns": [{"value": "uid", "isExpression": false}], "entityType": "indexes"},
    {"name": "record_uid_idx", "table": "records", "isUnique": true, "columns": [{"value": "uid", "isExpression": false}], "entityType": "indexes"}
  ]
}`
	const snapshotWithMalformedOtherIndex = `{
  "version": "7",
  "dialect": "sqlite",
  "id": "b",
  "prevIds": ["a"],
  "ddl": [
    {"name": "records", "entityType": "tables"},
    {"name": "uid", "table": "records", "type": "text(30)", "notNull": true, "entityType": "columns"},
    {"name": "record_uid_alt_idx", "table": "records", "isUnique": true, "columns": ["uid"], "entityType": "indexes"},
    {"name": "record_uid_idx", "table": "records", "isUnique": true, "columns": [{"value": "uid", "isExpression": false}], "entityType": "indexes"}
  ]
}`
	drizzleTypes := `export function sqliteTable(...args: any[]): any;
export function integer(...args: any[]): any;
export function text(...args: any[]): any;
export function uniqueIndex(...args: any[]): { on: (...cols: any[]) => any };`
	for _, tc := range []struct {
		name     string
		snapshot string
		wantHide bool
	}{
		{"only uniqueIndex in latest v7 snapshot", snapshotOnlyIndex, true},
		{"both unique constraint and uniqueIndex in snapshot", snapshotWithBoth, false},
		{"two unique indexes in snapshot", snapshotWithOtherUniqueIndex, false},
		{"unknown column shape on other unique index stays visible", snapshotWithMalformedOtherIndex, false},
		{"no snapshot file", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{
				"package.json":            sqlitePkg,
				"src/db/schema/schema.ts": schemaTS,
				"node_modules/drizzle-orm/sqlite-core/index.d.ts": drizzleTypes,
			}
			if tc.snapshot != "" {
				files["src/db/migrations/20261201000000_init/snapshot.json"] = tc.snapshot
			}
			findings := drizzleSchemaFindings(t, files)
			if len(findings) != 1 {
				t.Fatalf("got %d findings, want 1", len(findings))
			}
			reason := findings[0].ContextualReason
			if tc.wantHide && !strings.Contains(reason, "snapshot") {
				t.Errorf("expected contextualReason citing snapshot, got %q", reason)
			}
			if !tc.wantHide && reason != "" {
				t.Errorf("expected visible finding (empty contextualReason), got %q", reason)
			}
		})
	}
}
