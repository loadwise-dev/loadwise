package maint

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

type singleFileLoader struct {
	name string
	file *sitefix.File
}

func (l singleFileLoader) Load(name string) *sitefix.File {
	if name == l.name {
		return l.file
	}
	return nil
}

func TestTypedParametersDefersUnorderedAndRejectsUnprintable(t *testing.T) {
	// `loose` has an unordered union AND matches unprintableType (`any` / `...`), so both TypeScript and
	// typescript-go refuse it without needing to agree on union member order.
	// `action` has an unordered literal union that IS printable, so typedParameters marks it unordered instead of
	// panicking.
	code := `declare const loose: { f: (...args: any[]) => void } | 'any' | null;
declare const action: 'create' | 'edit' | 'create-template';
function useLoose() { return loose; }
function useAction() { return action; }
`
	source := sitefix.Parse("C:/scratch/params.ts", code, core.ScriptKindTS)
	program := programFor(source)
	findVar := func(name string) (*ast.Node, *ast.Symbol) {
		var found *ast.Node
		var walk func(*ast.Node) bool
		walk = func(node *ast.Node) bool {
			if ast.IsIdentifier(node) && node.Text() == name && parent(node) != nil && ast.IsReturnStatement(parent(node)) {
				found = node
				return true
			}
			node.ForEachChild(walk)
			return found != nil
		}
		source.AsNode().ForEachChild(walk)
		if found == nil {
			t.Fatalf("identifier %q not found", name)
		}
		return found, program.checker.GetSymbolAtLocation(found)
	}

	looseNode, looseSym := findVar("loose")
	looseVar := &freeVariable{symbol: looseSym, first: looseNode}
	if _, _, ok := typedParameters([]*freeVariable{looseVar}, nil, program.checker, source.AsNode()); ok {
		t.Errorf("expected unprintable unordered union `loose` to be rejected (ok=false)")
	}

	actionNode, actionSym := findVar("action")
	actionVar := &freeVariable{symbol: actionSym, first: actionNode}
	params, unordered, ok := typedParameters([]*freeVariable{actionVar}, nil, program.checker, source.AsNode())
	if !ok {
		t.Fatalf("expected printable union `action` to succeed with unordered=true")
	}
	if !unordered {
		t.Errorf("expected `action` params %v to be marked unordered=true", params)
	}
	if len(params) != 1 || !strings.HasPrefix(params[0], "action: ") {
		t.Errorf("unexpected params: %v", params)
	}
}

func TestMemberNameTakenIgnoresJSDocImplements(t *testing.T) {
	code := `/**
 * @implements IUnknownProvider
 */
class Provider {
  get(x) {
    return x;
  }
}
`
	source := sitefix.Parse("C:/scratch/provider.js", code, core.ScriptKindJS)
	program := programFor(source)
	var classNode *ast.Node
	source.AsNode().ForEachChild(func(node *ast.Node) bool {
		if node.Kind == ast.KindClassDeclaration {
			classNode = node
			return true
		}
		return false
	})
	if classNode == nil {
		t.Fatal("class declaration not found")
	}
	if memberNameTaken(classNode, "tryParse", program.checker) {
		t.Errorf("expected JSDoc @implements with unresolved type not to mark `tryParse` as taken")
	}
	if !memberNameTaken(classNode, "get", program.checker) {
		t.Errorf("expected declared method `get` to still be marked as taken")
	}
}

func TestExtractionDefersUndecidedForRejectedCandidate(t *testing.T) {
	// An extraction whose parameter type is an unordered union that exceeds maxSignatureLength is discarded by both
	// TypeScript and typescript-go, so deep-control-flow must not report it as undecided.
	code := `type VeryLongUnionMemberOne = { firstPropertyWithALongName: string };
type VeryLongUnionMemberTwo = { secondPropertyWithALongName: number };
function deep(a: boolean, b: boolean, c: boolean, d: boolean, veryLongParameter: VeryLongUnionMemberOne | VeryLongUnionMemberTwo) {
  if (a) {
    if (b) {
      if (c) {
        if (d) {
          try {
            const parsed = JSON.parse(String(veryLongParameter));
            console.log(parsed);
          } catch (err) {
            console.log(err);
          }
        }
      }
    }
  }
}
`
	fileName := "C:/scratch/deep.ts"
	source := sitefix.Parse(fileName, code, core.ScriptKindTS)
	file := sitefix.NewFile(fileName, fileName, code, source)
	loader := singleFileLoader{name: fileName, file: file}
	line := 12 // `catch (err)` line
	col := strings.Index(strings.Split(code, "\n")[line-1], "catch") + 1
	finding := jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: "deep-control-flow"},
		jsv.Member{Key: "file", Value: fileName},
		jsv.Member{Key: "line", Value: float64(line)},
		jsv.Member{Key: "column", Value: float64(col)},
	)
	undecided := false
	Attach([]*jsv.Object{finding}, loader, Options{
		NoComments: true,
		Undecided:  func(*jsv.Object) { undecided = true },
	})
	if undecided {
		t.Errorf("expected rejected long-signature unordered extraction not to trigger Undecided")
	}
}
