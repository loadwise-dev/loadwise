package ormprisma

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Watch mode analyses an unchanged file's nodes again, and the schema readers keep their tables on them.
func TestRedundantIndexIsReportedOnEveryAnalysisOfTheSameSource(t *testing.T) {
	cases := []struct {
		name, file string
		files      map[string]string
		line       int
	}{
		{"drizzle table", "schema.ts", map[string]string{
			"schema.ts": `import { pgTable, uuid, text, index } from 'drizzle-orm/pg-core';
export const orders = pgTable('orders', { tenantId: uuid(), status: text() }, (table) => [
  index('a_idx').on(table.tenantId),
  index('ab_idx').on(table.tenantId, table.status),
]);
`,
			"node_modules/drizzle-orm/pg-core/index.d.ts": "export function pgTable(name: string, columns: object, extra?: (table: any) => unknown[]): any;\n" +
				"export function uuid(): any; export function text(): any; export function index(name: string): { on(...columns: unknown[]): any };",
			"package.json": `{"dependencies":{"drizzle-orm":"1"}}`,
		}, 3},
		{"inherited typeorm index", "base.entity.ts", map[string]string{
			"base.entity.ts": `import { Column, Index, PrimaryGeneratedColumn } from 'typeorm';
export abstract class TenantBaseEntity {
  @PrimaryGeneratedColumn('uuid')
  id!: string;

  @Index()
  @Column()
  schoolId!: string;
}
`,
			"entities.ts": `import { Column, Entity, Index } from 'typeorm';
import { TenantBaseEntity } from './base.entity';
@Entity('years')
@Index(['schoolId', 'status'])
export class AcademicYear extends TenantBaseEntity {
  @Column()
  status!: string;
}
`,
			"node_modules/typeorm/index.d.ts": "export function Column(options?: unknown): any; export function Entity(name?: string): any;\n" +
				"export function Index(...args: unknown[]): any; export function PrimaryGeneratedColumn(type?: string): any;",
			"package.json": `{"dependencies":{"typeorm":"1"}}`,
		}, 8},
	}
	for _, test := range cases {
		project := testprogram.New(t, test.files)
		file := project.File(t, test.file)
		analyze := func() []int {
			lines := []int{}
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Reporter = func(_ *rule.Context, reported rule.Report) {
				node, id := reported.Node, reported.RuleID
				if id == redundantIndexRuleID {
					target := ast.GetSourceFileOfNode(node)
					lines = append(lines, scanner.GetECMALineOfPosition(target, scanner.SkipTrivia(target.Text(), node.Pos()))+1)
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					CheckIndexUsage(node, context)
				}
			})
			return lines
		}
		if first, second := analyze(), analyze(); !slices.Equal(first, []int{test.line}) || !slices.Equal(second, first) {
			t.Errorf("%s: first %v, second %v", test.name, first, second)
		}
	}
}
