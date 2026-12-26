package maint

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestTypedParametersRejectsUnprintableAndOrdersAUnion(t *testing.T) {
	// `loose` cannot be written down; `action` is printed although TypeScript could list its members in another order.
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
	if _, ok := typedParameters([]*freeVariable{looseVar}, nil, program.checker, source.AsNode()); ok {
		t.Errorf("expected unprintable unordered union `loose` to be rejected (ok=false)")
	}

	actionNode, actionSym := findVar("action")
	actionVar := &freeVariable{symbol: actionSym, first: actionNode}
	params, ok := typedParameters([]*freeVariable{actionVar}, nil, program.checker, source.AsNode())
	if !ok {
		t.Fatalf("expected printable union `action` to succeed")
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
