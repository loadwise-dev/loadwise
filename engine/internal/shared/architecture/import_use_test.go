package architecture

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func edgesTo(t *testing.T, target, file, source string, options *core.CompilerOptions) []model.ModuleEdge {
	t.Helper()
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/project/" + file, Path: "/project/a"}, source, core.GetScriptKindFromFileName(file))
	resolve := func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) { return target, true }
	return CollectEdges(parsed, file, resolve, options)
}

func TestWrappedRequireEdges(t *testing.T) {
	for _, test := range []struct {
		source string
		kind   model.ImportKind
	}{
		{"(require)('./b');", model.ImportKindEager},
		{"((require as NodeRequire)!)('./b');", model.ImportKindEager},
		{"function load() { return (require)('./b'); }", model.ImportKindDeferred},
		{"function load(require) { return (require as NodeRequire)('./b'); }", ""},
		{"{ const require = customLoader; (require)('./b'); }", ""},
		{"(service.require)('./b');", ""},
		{"(require)?.('./b');", ""},
		{"(require)('./b', options);", ""},
	} {
		edges := edgesTo(t, "b.ts", "a.ts", test.source, &core.CompilerOptions{})
		if test.kind == "" {
			if len(edges) != 0 {
				t.Errorf("%s: unexpected edges %+v", test.source, edges)
			}
			continue
		}
		if len(edges) != 1 || edges[0].Kind != test.kind || edges[0].To != "b.ts" {
			t.Errorf("%s: got %+v, want one %s edge to b.ts", test.source, edges, test.kind)
		}
	}
}

func TestImportsOfTypesOnly(t *testing.T) {
	cases := []struct {
		file, source string
		want         bool
	}{
		{"a.ts", "import { type Role } from './b';\nexport const user = (role: Role) => role;", true},
		{"a.ts", "import { Role } from './b';\nexport const user = (role: Role) => role;", true},
		{"a.ts", "import Role, * as roles from './b';\nexport class User implements Role { role!: roles.Role; }", true},
		{"a.ts", "import { Role } from './b';\nexport const user: typeof Role = make();", true},
		{"a.ts", "import { Role } from './b';\nexport const user = 1;", true},
		{"a.ts", "import { Role } from './b';\nexport const user = (Role: string, other: Role) => Role;", true},
		{"a.ts", "export { type Role } from './b';", true},
		{"a.ts", "import { type Role, admin } from './b';\nexport const user: Role = admin;", false},
		{"a.ts", "import { Role } from './b';\nexport const user = (role: Role) => role === Role.Admin;", false},
		{"a.ts", "import { Role } from './b';\nexport class User extends Role {}", false},
		{"a.ts", "import { Role } from './b';\nexport { Role };", false},
		{"a.ts", "import { Role } from './b';\nexport default Role;", false},
		{"a.ts", "import * as roles from './b';\nimport Role = roles.nested.Role;\nexport const user = new Role();", false},
		{"a.ts", "import { Role } from './b';\nexport class User { @Column() role!: Role; }", false},
		{"a.ts", "import { Role } from './b';\n@Injectable() export class User { constructor(private role: Role) {} }", false},
		{"a.ts", "import { Role } from './b';\nexport class User { @ManyToOne(() => Role) role!: string; }", false},
		{"a.tsx", "import { Role } from './b';\nexport const User = () => <Role />;", false},
		{"a.tsx", "/** @jsx h */\nimport { h } from './b';\nexport const User = () => <div />;", false},
		{"a.ts", "import {} from './b';", false},
		{"a.ts", "import './b';", false},
		{"a.ts", "export {} from './b';", false},
		{"a.ts", "export * from './b';", false},
		{"a.ts", "export { type Role, admin } from './b';", false},
		{"a.js", "import { Role } from './b';\n/** @type {Role} */ export const user = 1;", false},
	}
	for _, test := range cases {
		edges := edgesTo(t, "b.ts", test.file, test.source, &core.CompilerOptions{VerbatimModuleSyntax: core.TSTrue})
		if len(edges) != 1 || edges[0].Kind != model.ImportKindEager || edges[0].TypesOnly != test.want {
			t.Errorf("edges %+v, want types only %v\n%s", edges, test.want, test.source)
		}
	}
	for _, options := range []*core.CompilerOptions{{}, {IsolatedModules: core.TSTrue}} {
		if edges := edgesTo(t, "b.ts", "a.ts", cases[0].source, options); len(edges) != 0 {
			t.Errorf("an import that the compiler drops closes no cycle: %+v", edges)
		}
	}
}

func TestPackageInFileOfItsName(t *testing.T) {
	cases := []struct {
		source string
		want   int
	}{
		{"const esbuild = require('esbuild');\nesbuild.build();", 0},
		{"require('esbuild').build();", 0},
		{"import * as esbuild from 'esbuild';\nesbuild.build();", 0},
		{"// Rebuild the package exports\nimport * as esbuild from 'esbuild';\nesbuild.build();", 0},
		{"const esbuild = require('esbuild');\nconst exportOptions = { banner: 'export ready' };\nesbuild.build(exportOptions);", 0},
		{"require('./esbuild').build();", 1},
		{"import build from '@/esbuild';\nbuild();", 1},
		{"import 'esbuild';", 1},
		{"require('esbuild');", 1},
		{"import esbuild from 'esbuild';\nesbuild.build();\nexport default 1;", 1},
		{"import esbuild from 'esbuild';\nexport const build = esbuild.build;", 1},
		{"import esbuild from 'esbuild';\nexport { esbuild };", 1},
		{"const esbuild = require('esbuild');\nmodule.exports = () => esbuild.build();", 1},
		{"const esbuild = require('esbuild');\nmodule['exports'] = () => esbuild.build();", 1},
		{"const esbuild = require('esbuild');\nObject.defineProperty(module, 'exports', { value: esbuild.build });", 1},
		{"const esbuild = require('esbuild');\nObject.defineProperty(options, 'exports', { value: esbuild.build });", 0},
		{"const esbuild = require('esbuild');\nexports.build = esbuild.build;", 1},
	}
	for _, test := range cases {
		if edges := edgesTo(t, "esbuild.js", "esbuild.js", test.source, nil); len(edges) != test.want {
			t.Errorf("%d edges, want %d\n%s", len(edges), test.want, test.source)
		}
		if edges := edgesTo(t, "esbuild.js", "build.js", test.source, nil); len(edges) != 1 {
			t.Errorf("another file keeps its import: %+v\n%s", edges, test.source)
		}
	}
}
