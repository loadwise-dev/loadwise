package injectionmysql

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of the TypeScript db option shape tests.
func TestTypeormMongoFieldWithANonOptionValueStaysInTheFilter(t *testing.T) {
	for options, want := range map[string][]string{
		"{ 'take': { label: 'north' } }":                                              {"{ 'take': { label: 'north' } }"},
		"{ 'take': 5 }":                                                               {},
		"{ 'order': { label: 'ASC' } }":                                               {},
		"{ where: { label: 'north' }, 'take': 5 }":                                    {"{ label: 'north' }"},
		"{ where: { label: 'archive' }, where: { label: 'active' }, take: 5 }":        {"{ label: 'active' }"},
		"{ where: { label: 'archive' }, where: 'active' }":                            {"{ where: { label: 'archive' }, where: 'active' }"},
		"{ where: { label: 'archive' }, ...{ where: { label: 'active' } }, take: 5 }": {"{ label: 'active' }"},
		"{ order: {} as { id: 'ASC' } & { createdAt: 'DESC' } }":                      {},
		"{ order: {} as string & { __brand: 'x' } }":                                  {"{ order: {} as string & { __brand: 'x' } }"},
		"{ order: {} as (() => void) & { id: 'ASC' } }":                               {"{ order: {} as (() => void) & { id: 'ASC' } }"},
	} {
		project := testprogram.New(t, map[string]string{
			"main.ts": `import { MongoRepository } from 'typeorm';
declare const repo: MongoRepository;
declare function inspect(value: unknown): void;
inspect(repo.find(` + options + `));`,
			"node_modules/typeorm/index.d.ts": "export declare class MongoRepository { find(options: unknown): unknown }",
		})
		sourceFile := project.File(t, "main.ts")
		base := &rule.Context{Checker: project.Checker, File: sourceFile}
		context := &model.SecurityRuleContext{Context: base, LibraryCall: func(call *ast.Node) *model.LibraryCall {
			return securitybindings.LibraryCall(call, base)
		}}
		filters, _ := ormFilterArguments(testprogram.SinkArgument(t, sourceFile, "inspect"), "find", context)
		got := []string{}
		for _, argument := range filters {
			got = append(got, testprogram.Text(sourceFile, argument.filter))
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: %q", options, got)
		}
	}
}
