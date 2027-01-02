package orm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestServicePeerLines(t *testing.T) {
	const query = "const rows = await prisma.user.findMany();"
	const handler = "export async function direct(req: any, res: any) {"
	const service = "export async function loadUsers() {"
	for _, example := range []struct {
		name, source string
		line         int
	}{
		{"two functions on one line", handler + query + "res.json(rows); } " + service + query + "return rows; }", 0},
		{"trimmed CRLF", handler + "\r\n  " + query + "\r\nres.json(rows); }\r\n" + service + "\r\n\t" + query + "\r\nreturn rows; }", 4},
		{"line separator before handler", service + "\n" + query + "\nreturn rows;\u2028}\n" + handler + "\n" + query + "\nres.json(rows); }", 1},
		{"bare CR before handler", service + "\n" + query + "\nreturn rows;\r}\n" + handler + "\n" + query + "\nres.json(rows); }", 1},
		{"escaped method", service + "prisma.user.f\\u0069ndMany(); } " + handler + "res.json(prisma.user.f\\u0069ndMany()); }", 0},
		{"bare Knex on same line", service + "return knex('users'); } " + handler + query + "res.json(rows); }", 0},
		{"different source text", handler + "\n" + query + "\nres.json(rows); }\n" + service + "\nreturn prisma.user.findMany(); }", -1},
		{"handler calls only", handler + "res.json(await prisma.user.findMany()); }", -1},
		{"array callback", handler + "res.json(users.find(row => row.active)); } " + service + query + "return rows; }", -1},
	} {
		t.Run(example.name, func(t *testing.T) {
			file := ast.GetSourceFileOfNode(parseFunction(t, example.source))
			got := possibleServiceLines(file)
			if example.line < 0 && len(got) != 0 || example.line >= 0 && (len(got) != 1 || !got[example.line]) {
				t.Fatalf("got %v, expected peer line %d", got, example.line)
			}
		})
	}
}

func TestManagerAccountProof(t *testing.T) {
	for _, example := range []struct {
		arguments string
		confirmed bool
	}{
		{"User", true},
		{"User, {order: {email: 'ASC'}}", true},
		{"User, {where: {email: 'user@example.test'}}", false},
		{"User, {take: 10}", false},
	} {
		t.Run(example.arguments, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/typeorm/index.d.ts": `export declare function Entity(): any;
					export declare function Column(options: object): any;
					export declare class EntityManager { find(entity: any, options?: object): Promise<any[]>; }`,
				"pages/api/list.ts": `import {Entity, Column, EntityManager} from "typeorm";
					@Entity() class User { @Column({unique: true}) email!: string; }
					declare const manager: EntityManager;
					export default async function handler(req: any, res: any) {
						const rows = await manager.find(` + example.arguments + `);
						res.json(rows);
					}`,
			})
			project.Engine.FS = programFS{project.FS, project.Engine}
			project.Engine.Scan.FS = project.Engine.FS
			file := project.File(t, "pages/api/list.ts")
			for _, proofOnly := range []bool{true, false} {
				project.Engine.Scan.ProofOnlyRules = map[string]bool{"unbounded-list-query": proofOnly}
				context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
				confirmed := false
				context.Reporter = func(_ *rule.Context, report rule.Report) {
					confirmed = confirmed || report.Details != nil && report.Details.String("confidenceReason") == evidence.EveryAccountListed
				}
				tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
					if ast.IsCallExpression(node) {
						UnboundedListQueriesCheck(context, node)
					}
				})
				if confirmed != example.confirmed {
					t.Errorf("proofOnly=%t: confirmed=%t, want %t", proofOnly, confirmed, example.confirmed)
				}
			}
		})
	}
}
