package architecture

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestCliHelperReachabilityThroughBaseURL(test *testing.T) {
	const helper = "src/helper.ts"
	source := parseCase(helper, "export function run() {}")
	for _, scenario := range []struct {
		name      string
		options   string
		specifier string
		cliOnly   bool
	}{
		{"unresolved import", `{}`, "helper", true},
		{"baseUrl only", `{"baseUrl":"src"}`, "helper", false},
		{"paths relative to baseUrl", `{"baseUrl":"src","paths":{"@app/*":["*"]}}`, "@app/helper", false},
		{"paths relative to config", `{"paths":{"@app/*":["./src/*"]}}`, "@app/helper", false},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			files := vfstest.FromMap(map[string]string{
				"/proj/tsconfig.json":  `{"compilerOptions":` + scenario.options + `}`,
				"/proj/" + helper:      source.Text(),
				"/proj/scripts/job.ts": "import { run } from '../src/helper'; run()",
				"/proj/server.ts":      "import { run } from '" + scenario.specifier + "'; run()",
			}, true)
			if result := IsCliOnlyReachableHelper(files, source, helper, nil); result != scenario.cliOnly {
				test.Fatalf("CLI-only reachability = %v, want %v", result, scenario.cliOnly)
			}
		})
	}
}

func TestImportedFilesScanner(test *testing.T) {
	cases := []struct {
		name string
		file string
		text string
		want []string
	}{
		{
			name: "no keywords fast path",
			file: "a.ts",
			text: "const x = 1 + 2; console.log(x);",
			want: nil,
		},
		{
			name: "static side-effect type imports and export-from",
			file: "a.ts",
			text: `
				import "side-effect";
				import a, { b, c as d } from "./mod";
				import type { T } from "./types";
				import * as ns from "./ns";
				export { b, c as e } from "./reexport";
				export type { T as U } from "./reexport-types";
				export * from "./all";
				export * as sub from "./sub";
				export const obj = { from: "not-an-import" };
			`,
			want: []string{"side-effect", "./mod", "./types", "./ns", "./reexport", "./reexport-types", "./all", "./sub"},
		},
		{
			name: "import-equals dynamic import import-type require define",
			file: "a.ts",
			text: `
				import x = require("./eq");
				const d = import("./dyn");
				type Ty = import("./ty").Foo;
				const r1 = require("./req1");
				const r2 = module.require("./req2");
				const r3 = obj?.require("./skip-optional");
				const r4 = require<string>("./skip-generic");
				define(["./amd1", "./amd2"], () => {});
				define("named", ["./amd3"], () => {});
				const s = ` + "`import \"fake\" ${require('./real-in-tpl')} export { a } from \"fake2\"`" + `;
				// import "commented"
				/* export * from "block-commented" */
			`,
			want: []string{"./eq", "./dyn", "./ty", "./req1", "./req2", "./amd1", "./amd2", "./amd3", "./real-in-tpl"},
		},
	}
	for _, tc := range cases {
		test.Run(tc.name, func(test *testing.T) {
			got := importedFiles(tc.file, tc.text)
			if !reflect.DeepEqual(got, tc.want) {
				test.Fatalf("importedFiles(%s) = %#v, want %#v", tc.file, got, tc.want)
			}
		})
	}
}
