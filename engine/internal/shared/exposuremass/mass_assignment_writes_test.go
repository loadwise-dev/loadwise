package exposuremass_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of the TypeScript db option shape tests.
func TestMikroOrmWritesThroughWrappersAndForkedManagers(t *testing.T) {
	for _, expression := range []string{"wrapped.assign({ label: 'draft' })", "manager.fork().assign(entity, { label: 'draft' })"} {
		project := testprogram.New(t, map[string]string{
			"main.ts": `import { EntityManager, wrap as wrapRecord } from '@mikro-orm/core';
declare const manager: EntityManager, entity: object;
declare function inspect(value: unknown): void;
const wrapped = wrapRecord(entity);
inspect(` + expression + `);`,
			"node_modules/@mikro-orm/core/index.d.ts": "export declare class EntityManager { fork(): EntityManager; assign(row: object, data: object): object; }; " +
				"export declare function wrap(row: object): { assign(data: object): object };",
		})
		sourceFile := project.File(t, "main.ts")
		base := &rule.Context{Checker: project.Checker, File: sourceFile}
		context := &model.SecurityRuleContext{Context: base, LibraryCall: func(call *ast.Node) *model.LibraryCall {
			return securitybindings.LibraryCall(call, base)
		}}
		got := []string{}
		for _, value := range exposuremass.LibraryWrites(testprogram.SinkArgument(t, sourceFile, "inspect"), context) {
			got = append(got, testprogram.Text(sourceFile, value))
		}
		if !slices.Equal(got, []string{"{ label: 'draft' }"}) {
			t.Errorf("%s: %q", expression, got)
		}
	}
}
