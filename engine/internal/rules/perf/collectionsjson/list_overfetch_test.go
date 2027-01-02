package collectionsjson

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type listSchemaFS struct {
	vfs.FS
	program *rule.Program
}

func (files *listSchemaFS) LoadwiseProgram() *rule.Program { return files.program }
func (files *listSchemaFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

func TestPrismaUnusedListColumn(t *testing.T) {
	const schema = `datasource db {
  provider = "postgresql"
}
model Post {
  id       String @id
  slug     String @unique
  authorId String
  seriesId String
  position Int
  content  Json
  metadata Json
  @@unique([authorId, seriesId, position])
}`
	const projectID = "return rows.map(row => row.id)"
	cases := []struct {
		name, options, use string
		confirm            bool
	}{
		{"unpaginated", "", projectID, true},
		{"filtered", "{where: {authorId}, orderBy: {id: 'asc'}}", "return rows.map(row => { return {id: row.id} })", true},
		{"two maps", "{}", "rows.map(row => row.metadata); " + projectID, true},
		{"wide field read", "{}", "return rows.map(row => row.content)", false},
		{"row method", "{}", "return rows.map(row => row.valueOf().content)", false},
		{"computed field", "{}", "return rows.map(row => [row.id, row.contentPreview])", false},
		{"row escape", "{}", "return rows.map(row => consume(row))", false},
		{"array escape", "{}", "consume(rows); " + projectID, false},
		{"filter returns rows", "{}", "return rows.filter(row => row.id)", false},
		{"third parameter", "{}", "return rows.map((row, i, all) => row.id + all[i].content)", false},
		{"arguments", "{}", "return rows.map(function(row) { return row.id + arguments[2][0].content })", false},
		{"opaque", "options", projectID, false},
		{"spread", "{...options}", projectID, false},
		{"computed", "{[key]: value}", projectID, false},
		{"projection", "{select}", projectID, false},
		{"page", "{take: 500}", projectID, false},
		{"dynamic page", "{take}", projectID, false},
		{"opaque filter", "{where: options}", projectID, false},
		{"primary", "{where: {id}}", projectID, false},
		{"unique", "{where: {slug}}", projectID, false},
		{"middle key only", "{where: {seriesId: seriesId}}", projectID, true},
		{"partial compound key", "{where: {authorId, seriesId}}", projectID, true},
		{"full compound key", "{where: {position: 1, seriesId, authorId}}", projectID, false},
		{"generated compound field", "{where: {authorId_seriesId_position: {authorId, seriesId, position}}}", projectID, false},
		{"spread might complete key", "{where: {seriesId, ...other}}", projectID, false},
		{"partial with unique key", "{where: {seriesId, slug}}", projectID, false},
		{"partial with opaque condition", "{where: {seriesId, AND: conditions}}", projectID, false},
	}
	var source strings.Builder
	source.WriteString("declare const prisma: any;\n")
	for index, test := range cases {
		fmt.Fprintf(&source, "async function list%d() { const rows = await prisma.post.findMany(%s); %s }\n", index, test.options, test.use)
	}
	project := testprogram.New(t, map[string]string{
		"package.json": "{}", "prisma/schema.prisma": schema, "main.ts": source.String(),
	})
	file := project.File(t, "main.ts")
	project.Engine.FS = &listSchemaFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	confirmed := map[int]bool{}
	context.Reporter = func(context *rule.Context, report rule.Report) {
		if report.RuleID == listOverfetchRuleID && report.Details != nil && report.Details.String("confidence") == "confirmed" {
			line, _ := context.LineAndColumn(context.Start(report.Node))
			confirmed[line] = true
			if report.Details.String("confidenceReason") != evidence.UnusedListColumn || evidence.UnusedListColumn == "" {
				t.Errorf("unexpected evidence on line %d", line)
			}
		}
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			ListOverfetchCheck(node, context)
		}
	})
	for index, test := range cases {
		if got := confirmed[index+2]; got != test.confirm {
			t.Errorf("%s: confirmed=%v, want %v", test.name, got, test.confirm)
		}
	}
}
