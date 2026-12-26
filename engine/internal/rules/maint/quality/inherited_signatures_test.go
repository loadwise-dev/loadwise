package quality

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestInheritedParameterContracts(t *testing.T) {
	const parameters = "name: string, ids: number[], offset: number, page: number, total: boolean, label?: string"
	const contract = "interface Port { load(" + parameters + "): void }"
	const implementation = "class Client implements Port { load(" + parameters + ") {} }"
	const base = "abstract class Base { abstract load(" + parameters + "): void }"
	const subclass = "class Client extends Base { load(" + parameters + ") {} }"
	for _, test := range []struct {
		name    string
		source  string
		context bool
	}{
		{"interface", contract + implementation, true},
		{"abstract", base + subclass, true},
		{"renamed parameter", contract + strings.Replace(implementation, "label", "title", 1), true},
		{"new method", base + strings.Replace(subclass, "load", "publish", 1), false},
		{"static method", base + strings.Replace(subclass, "load", "static load", 1), false},
		{"private method", base + strings.Replace(subclass, "load", "private load", 1), false},
		{"missing base", subclass, false},
		{"different type", contract + strings.Replace(implementation, "number[]", "string[]", 1), false},
		{"shorter contract", strings.Replace(contract, ", label?: string", "", 1) + implementation, false},
		{"different optionality", strings.Replace(contract, "label?", "label", 1) + implementation, false},
		{"optional method", strings.Replace(contract, "load(", "load?(", 1) + implementation, false},
		{"not explicitly typed", contract + strings.Replace(implementation, "name: string", "name", 1), false},
		{"unrelated contract", contract + "class Client { load(" + parameters + ") {} }", false},
		{"concrete base", "class Base { load() {} }" + subclass, false},
		{"constructor", base + strings.Replace(subclass, "load", "constructor", 1), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := vfstest.FromMap(map[string]string{"/app/package.json": "{}"}, true)
			source := parseTypeScript(test.source, "/app/client.ts")
			findings := CheckSizeLimits(files, source, "client.ts", nil, nil)
			if len(findings) != 1 || findings[0].RuleID() != "long-parameter-list" {
				t.Fatalf("expected a long parameter list, got %v", findings)
			}
			original := findings[0]
			ContextualizeInheritedSignatures(source, findings, architecturequalitydata.IsolatedChecker(files, source), func(*ast.Node) *ast.SourceFile {
				t.Fatal("local contract unexpectedly read another file")
				return nil
			})
			if reason := findings[0].String("contextualReason"); (reason != "") != test.context {
				t.Errorf("unexpected contextual reason %q", reason)
			}
			if original.String("contextualReason") != "" {
				t.Error("mutated original file facts")
			}
		})
	}
}
