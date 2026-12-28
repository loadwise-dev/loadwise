package quality

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestNestFactoryParameters(test *testing.T) {
	const provider = "provide: 'Report', inject: [A, B, C, D, E, 'F'], useFactory: (a, b, c, d, e, f) => build(a, f)"
	const source = "import { Module as Nest } from '@nestjs/common';\n@Nest({ providers: [{ " + provider + " }] })\nexport class ReportModule {}"
	const file = "src/example.ts"
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	check := func(text string, wantFinding bool) {
		test.Helper()
		parsed := parseTypeScript(text, "/project/"+file)
		findings := CheckSizeLimits(fileSystem, parsed, file, nil, nil)
		if wantFinding {
			if len(findings) != 1 || findings[0].RuleID() != "long-parameter-list" {
				test.Errorf("expected a long parameter finding for %s, got %v", text, findings)
			}
		} else if len(findings) != 0 {
			test.Errorf("unexpected findings for %s: %v", text, findings)
		}
	}
	check(source, false)
	check(strings.NewReplacer("Module as Nest", "Module", "@Nest", "@Module").Replace(source), false)
	check(strings.NewReplacer("useFactory: (", "useFactory: function (", "=> build(a, f)", "{ return build(a, f); }").Replace(source), false)
	check("const callback = { "+provider+" };", true)
	check(strings.NewReplacer("@Nest", "function setup(Nest) { @Nest", "export class ReportModule {}", "class ReportModule {} }").Replace(source), true)
	for _, change := range [][2]string{
		{"build(a, f)", "((g, h, i, j, k, l) => g)"},
		{"@nestjs/common", "other"},
		{"Module as Nest", "Other as Nest"},
		{"import {", "import type {"},
		{"Module as Nest", "type Module as Nest"},
		{"providers:", "exports:"},
		{"providers:", "...metadata, providers:"},
		{"providers: [", "providers: [...others, "},
		{"provide: 'Report',", ""},
		{"inject:", "useValue: value, inject:"},
		{"inject:", "...base, inject:"},
		{"inject:", "inject: [], inject:"},
		{"inject:", "[key]: [], inject:"},
		{"A, B", "A"},
		{"A, B", "A, ...tokens"},
		{"A, B", "A, token()"},
		{"A, B", "A, "},
		{"a, b", "a = 1, b"},
		{"e, f)", "e, ...f)"},
		{"useFactory: (a, b, c, d, e, f) => build(a, f)", "useFactory(a, b, c, d, e, f) {}"},
	} {
		check(strings.Replace(source, change[0], change[1], 1), true)
	}
}
