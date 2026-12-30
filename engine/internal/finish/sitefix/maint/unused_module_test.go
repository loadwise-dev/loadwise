package maint

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestUnusedFixKeepsModuleScope(test *testing.T) {
	const typeImport = "import type { Unused } from './types';\n"
	const declarations = "declare global { interface Window { ready: boolean } }\n"
	const private = "const _local = 42;\n"
	const callback = "const unused = () => import.meta.url;\n"
	for _, sample := range []struct {
		name, code, want string
		review           bool
	}{
		{"last type import", typeImport + declarations, "export {};\n" + declarations, false},
		{"private binding", typeImport + private, "export {};\n" + private, false},
		{"public value remains", typeImport + "export const value = 1;\n", "export const value = 1;\n", false},
		{"other marker", typeImport + "export {};\n", "export {};\n", false},
		{"kept import.meta", typeImport + "const _url = import.meta.url;\n", "const _url = import.meta.url;\n", false},
		{"value import needs review", "import { Unused } from './types';\nexport {};\n", "export {};\n", true},
		{"last import.meta", callback + private, "", false},
		{"removable markers", typeImport + callback + private, "", false},
		{"bare import", callback + "import './init';\n", "import './init';\n", false},
		{"explicit marker", callback + "export {};\n", "export {};\n", false},
	} {
		test.Run(sample.name, func(test *testing.T) {
			const name = "module.ts"
			file := helperFile(name, sample.code)
			loader := singleFileLoader{name: name, file: file}
			run := newRun(loader, Options{NoComments: true})
			findings := rootunused.CheckUnusedBindings(file.Source, name, nil)
			if len(findings) == 0 {
				test.Fatal("expected a detected unused binding")
			}
			// The callback is the last finding when there is also an unused type import.
			finding := findings[len(findings)-1]
			input, ok := run.builderInputFor(jsv.NewObject(
				jsv.Member{Key: "file", Value: name},
				jsv.Member{Key: "line", Value: float64(finding.Line())},
				jsv.Member{Key: "column", Value: float64(finding.Column())},
			), name)
			if !ok {
				test.Fatal("missing builder input")
			}
			result := run.registry()[finding.RuleID()](input)
			if result == nil || len(result.Edits) == 0 {
				if sample.want != "" {
					test.Fatal("expected an edit")
				}
				return
			}
			got := sitefix.ApplyEdits(sample.code, result.Edits)
			if got != sample.want || result.RequiresReview != sample.review || !ast.IsExternalModule(helperFile(name, got).Source) {
				test.Errorf("after = %q, review = %v, want %q, review = %v", got, result.RequiresReview, sample.want, sample.review)
			}
		})
	}
}

func TestCombinedImportRemovalKeepsModuleScope(test *testing.T) {
	const declaration = "import type { First, Second } from './types';"
	afters := []string{"import type { First } from './types';", "import type { Second } from './types';"}
	if combined, ok := CombineImportRemovals(declaration, afters); !ok || combined != "export {};" {
		test.Errorf("combined = %q, ok = %v", combined, ok)
	}
}
