package orm

import (
	"strings"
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

func TestWholeSequelizeAccountTableProof(t *testing.T) {
	const model = `import { Model } from "sequelize";
		class User extends Model {}
		export const setup = (sequelize: object) => {
			User.init({email: {unique: true}}, {sequelize, tableName: "Users"});
			User.addHook("afterValidate", () => {});
		};
		export { User as UserModel };`
	const handler = `import { UserModel as Accounts } from "../../model";
		export default async function handler(req: any, res: any) {
			const users = await Accounts.findAll(OPTIONS);
			res.json(users);
		}`
	for _, example := range []struct {
		name, before, after, options string
		reported, confirmed          bool
	}{
		{"aliased model", "", "", "", true, true},
		{"nonunique email", "unique: true", "unique: false", "", true, false},
		{"default scope", "tableName:", "defaultScope: { limit: 5 }, tableName:", "", true, false},
		{"spread", "tableName:", "...defaults, tableName:", "", true, false},
		{"find hook", "afterValidate", "beforeFind", "", true, false},
		{"filter", "", "", "{where: {active: true}}", true, false},
		{"limit", "", "", "{limit: 10}", false, false},
	} {
		t.Run(example.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/sequelize/index.d.ts": `export class Model {
					static init(columns: object, options: object): void;
					static addHook(event: string, fn: Function): void;
					static findAll(options?: object): Promise<Model[]>;
				}`,
				"model.ts":          strings.Replace(model, example.before, example.after, 1),
				"pages/api/list.ts": strings.Replace(handler, "OPTIONS", example.options, 1),
			})
			project.Engine.FS = programFS{project.FS, project.Engine}
			project.Engine.Scan.FS = project.Engine.FS
			file := project.File(t, "pages/api/list.ts")
			for _, proofOnly := range []bool{false, true} {
				project.Engine.Scan.ProofOnlyRules = map[string]bool{"unbounded-list-query": proofOnly}
				context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
				reported, confirmed := false, false
				context.Reporter = func(_ *rule.Context, report rule.Report) {
					if report.RuleID == "unbounded-list-query" {
						reported = true
						confirmed = report.Details != nil && report.Details.String("confidenceReason") == evidence.EveryAccountListed
					}
				}
				UnboundedListQueriesCheck(context, testprogram.Find(file, ast.IsCallExpression))
				if (!proofOnly && reported != example.reported) || confirmed != example.confirmed {
					t.Errorf("proofOnly=%t: reported=%t, confirmed=%t", proofOnly, reported, confirmed)
				}
			}
		})
	}
}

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
