package collectionscollection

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

type partitionFS struct {
	vfs.FS
	program *rule.Program
}

func (files partitionFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }
func (files partitionFS) LoadwiseProgram() *rule.Program { return files.program }

func TestMembershipAcrossQueryPartitions(t *testing.T) {
	// Keep the arrays typed in every case, including the non-TypeORM lookalike.
	// Membership analysis requires the standard Array.includes method.
	const managerTypes = `
	export declare function Entity(): ClassDecorator;
	export declare function Column(options?: object): PropertyDecorator;
	export declare function PrimaryColumn(): PropertyDecorator;
	export declare function In(values: string[]): object;
	export declare class EntityManager {
		findBy(entity: unknown, where: object): Promise<{id: string; group: string; token: string; code: string; active: boolean}[]>;
	}`
	const source = `
	import {In, type EntityManager, Entity, PrimaryColumn, Column} from "typeorm";
	class Entry {}
	export async function compare(first: string, second: string, manager: EntityManager, other: any[]) {
		const rows = await manager.findBy(Entry, {group: In([first, second])});
		const left = rows.filter(item => item.group === first);
		const keys = rows.filter(item => item.group === second).map(item => item.token);
		return left.filter(row => row.active !== false && !keys.includes(row.token));
	}`
	for _, sample := range []struct {
		name, before, after string
		confirmed           bool
	}{
		{"same query", "", "", true},
		{"unresolved id", source, strings.ReplaceAll(source, "group", "id"), false},
		{"primary group", "class Entry {}", "@Entity() class Entry { @PrimaryColumn() group: string }", false},
		{"unique group", "class Entry {}", "@Entity() class Entry { @Column({unique: true}) group: string }", false},
		{"composite group", "class Entry {}", "@Entity() class Entry { @PrimaryColumn() group: string; @PrimaryColumn() token: string }", true},
		{"scoped TypeORM", "typeorm", "@vendor/typeorm", true},
		{"unrelated manager", "typeorm", "other-store", false},
		{"point query", "group: In([first, second])", "id: first", false},
		{"one group", "In([first, second])", "In([first])", false},
		{"bounded source", "rows.filter", "rows.slice(0, 3).filter", false},
		{"other collection", "rows.filter", "other.filter", false},
		{"same group", "=== second", "=== first", false},
		{"different key", "row.token", "row.code", false},
		{"fixed probe", "row.token", "first", false},
		{"mutated projection", "return left", "keys.length = 0; return left", false},
		{"escaped input", "return left", "const copy = left; copy.pop(); return left", false},
		{"early exit", "left.filter", "left.some", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/typeorm/index.d.ts":         managerTypes,
				"node_modules/@vendor/typeorm/index.d.ts": managerTypes,
				"node_modules/other-store/index.d.ts":     managerTypes,
				"partition.ts":                            strings.Replace(source, sample.before, sample.after, 1),
			})
			files := partitionFS{FS: project.FS, program: project.Engine}
			project.Engine.FS = files
			project.Engine.Scan.FS = files
			file := project.File(t, "partition.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			confirmed := false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				confirmed = report.Details != nil && report.Details.String("confidenceReason") == evidence.PartitionMembership
			}
			tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
				if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) && call.Expression().Name().Text() == "includes" {
					CheckMembership(call, context)
				}
			})
			if confirmed != sample.confirmed {
				t.Errorf("confirmed = %v, want %v", confirmed, sample.confirmed)
			}
		})
	}
}
