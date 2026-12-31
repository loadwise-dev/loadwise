package orm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type programFS struct {
	vfs.FS
	program *rule.Program
}

func (files programFS) LoadwiseProgram() *rule.Program { return files.program }
func (files programFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

func TestWholeAccountTableProof(t *testing.T) {
	const schema = `datasource db {
  provider = "sqlite"
}
model User {
  id    String @id
  email String @unique
  name  String
}
model Category {
  id   String @id
  name String @unique
}
`
	for _, example := range []struct {
		name, query string
		proven      bool
	}{
		{"every account", `prisma.user.findMany()`, true},
		{"every account ordered", `prisma.user.findMany({ orderBy: { name: 'asc' } })`, true},
		{"filtered accounts", `prisma.user.findMany({ where: { name: 'x' } })`, false},
		{"filter in a variable", `prisma.user.findMany({ where })`, false},
		{"options in a variable", `prisma.user.findMany(options)`, false},
		{"limited", `prisma.user.findMany({ take: 50 })`, false},
		{"catalog table", `prisma.category.findMany()`, false},
	} {
		for _, proofOnly := range []bool{false, true} {
			source := "declare const prisma: any;\nexport default async function handler(req: any, res: any) {\n" +
				"  const { where, options } = req.body;\n  const rows = await " + example.query + ";\n  res.status(200).json(rows);\n}\n"
			project := testprogram.New(t, map[string]string{"prisma/schema.prisma": schema, "package.json": `{}`, "pages/api/list.ts": source})
			file := project.File(t, "pages/api/list.ts")
			project.Engine.FS = programFS{project.FS, project.Engine}
			project.Engine.Scan.FS = project.Engine.FS
			if proofOnly {
				project.Engine.Scan.ProofOnlyRules = map[string]bool{"unbounded-list-query": true}
			}
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			proven := false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				proven = proven || report.Details != nil && report.Details.String("confidenceReason") == evidence.EveryAccountListed
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					UnboundedListQueriesCheck(context, node)
				}
			})
			if proven != example.proven {
				t.Errorf("%s (proofOnly=%v): proven=%v, want %v", example.name, proofOnly, proven, example.proven)
			}
		}
	}
}
