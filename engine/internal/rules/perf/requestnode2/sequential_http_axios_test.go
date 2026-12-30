package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSequentialHttpAxiosExports(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/axios/package.json": `{"name":"axios","types":"index.d.ts"}`,
		"node_modules/axios/index.d.ts": `
			export interface AxiosStatic {
				(url: string): Promise<unknown>;
				get(url: string): Promise<unknown>;
			}
			declare const axios: AxiosStatic;
			export default axios;
			export function request(config: object): Promise<unknown>;
			export function isAxiosError(value: unknown): boolean;
			export function isCancel(value: unknown): boolean;
			export function all(values: unknown[]): Promise<unknown[]>;
		`,
		"catalog.ts": `
			import api, { default as load, request as send, isAxiosError, isCancel as canceled, all } from "axios";
			async function catalog(urls: string[]) {
				for (const url of urls) {
					await api(url);
					await load(url);
					await api.get(url);
					await send({url});
					await isAxiosError(url);
					await canceled(url);
					await all([url]);
				}
			}
		`,
	})
	file := project.File(t, "catalog.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reports []string
	context.Reporter = func(context *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(report.Node))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			checkSequentialHttp(node, context)
		}
	}
	want := []string{"api(url)", "load(url)", "api.get(url)", "send({url})"}
	if !slices.Equal(reports, want) {
		t.Fatalf("request calls = %v, want %v", reports, want)
	}
}
