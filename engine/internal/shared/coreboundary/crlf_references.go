// Port of lib/reliability/crlf-references.ts.
package coreboundary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// LocalFunction is `ArrowFunction | FunctionDeclaration | FunctionExpression`: a node of one of those kinds.
type LocalFunction = ast.Node

type Scan struct {
	SourceFile       *ast.SourceFile
	Checker          *checker.Checker
	ReferencesByName *jskit.Map[string, *jskit.Map[*ast.Node, []*ast.Node]]
	// IdentifiersByName is optional in the TS (filled lazily); nil when undefined.
	IdentifiersByName *jskit.Map[string, []*ast.Node]
}

// IdentifierBinding ports identifierBinding.
func IdentifierBinding(identifier *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	parent := tsx.Parent(identifier)
	if parent != nil && ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
		return typeChecker.GetShorthandAssignmentValueSymbol(parent)
	}
	return typeChecker.GetSymbolAtLocation(identifier)
}

func identifiersByName(sourceFile *ast.SourceFile) *jskit.Map[string, []*ast.Node] {
	identifiers := jskit.NewMap[string, []*ast.Node]()
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) {
			return false
		}
		sameName, _ := identifiers.Get(node.Text())
		identifiers.Set(node.Text(), append(sameName, node))
		return false
	}, nil)
	return identifiers
}

func indexReferencesByDeclaration(nameText string, scan *Scan) *jskit.Map[*ast.Node, []*ast.Node] {
	referencesByDeclaration := jskit.NewMap[*ast.Node, []*ast.Node]()
	if scan.IdentifiersByName == nil {
		scan.IdentifiersByName = identifiersByName(scan.SourceFile)
	}
	identifiers := scan.IdentifiersByName
	// Resolve each spelling only on demand. Separate declarations keep shadowed names apart.
	nodes, _ := identifiers.Get(nameText)
	for _, node := range nodes {
		binding := IdentifierBinding(node, scan.Checker)
		if binding == nil {
			continue
		}
		for _, declaration := range binding.Declarations {
			matches, _ := referencesByDeclaration.Get(declaration)
			referencesByDeclaration.Set(declaration, append(matches, node))
		}
	}
	return referencesByDeclaration
}

// References ports references.
func References(name *ast.Node, declaration *ast.Node, scope *ast.Node, scan *Scan) []*ast.Node {
	referencesByDeclaration, known := scan.ReferencesByName.Get(name.Text())
	if !known {
		referencesByDeclaration = indexReferencesByDeclaration(name.Text(), scan)
		scan.ReferencesByName.Set(name.Text(), referencesByDeclaration)
	}
	matches, _ := referencesByDeclaration.Get(declaration)
	references := []*ast.Node{}
	for _, node := range matches {
		if node != name && node.Pos() >= scope.Pos() && node.End() <= scope.End() {
			references = append(references, node)
		}
	}
	return references
}

// RuntimeParameters ports runtimeParameters.
func RuntimeParameters(fn *LocalFunction) []*ast.Node {
	parameters := tsx.Parameters(fn)
	if len(parameters) > 0 && ast.IsIdentifier(parameters[0].Name()) && parameters[0].Name().Text() == "this" {
		return parameters[1:]
	}
	return parameters
}

func blockHasReturnOrThrow(root *ast.Node) bool {
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) || ast.IsThrowStatement(node) {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	tsx.ForEachChild(root, visit)
	return found
}

// HasAbruptFinallyOverride ports hasAbruptFinallyOverride.
func HasAbruptFinallyOverride(returnNode *ast.Node, fn *LocalFunction) bool {
	current := tsx.Parent(returnNode)
	for current != nil && current != fn {
		parent := tsx.Parent(current)
		if parent != nil && ast.IsTryStatement(parent) {
			try := parent.AsTryStatement()
			if try.FinallyBlock != nil &&
				(current == try.TryBlock || current == try.CatchClause) &&
				blockHasReturnOrThrow(try.FinallyBlock) {
				return true
			}
		}
		current = parent
	}
	return false
}
