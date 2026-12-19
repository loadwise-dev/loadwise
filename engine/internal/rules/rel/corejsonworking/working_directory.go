// Port of lib/reliability/working-directory.ts.

package corejsonworking

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreboundary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

func directoryChangeSites(scan *model.Scan) []*ast.Node {
	// The TS pattern /chdir|\\/ matches `chdir` or one backslash.
	text := scan.SourceFile.Text()
	if !strings.Contains(text, "chdir") && !strings.Contains(text, "\\") {
		return nil
	}
	changes := jskit.NewSet[*ast.Node]()
	relmisc.WalkNodes(scan.SourceFile.AsNode(), func(node *ast.Node) bool {
		if coreboundary.ChangesWorkingDirectory(node, scan.Checker) && !completedModuleSetup(node) {
			changes.Add(node)
		}
		return false
	}, nil)
	sites := changes.Values()
	hasExecutedOwner := false
	for _, site := range sites {
		if coreboundary.ExecutedOwner(site) != nil {
			hasExecutedOwner = true
			break
		}
	}
	if !hasExecutedOwner {
		return sites
	}
	callers := map[*ast.Node][]*ast.Node{}
	relmisc.WalkNodes(scan.SourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsCallExpression(node) {
			return false
		}
		callee := unwrapped(node.Expression())
		var symbolNode *ast.Node
		if ast.IsIdentifier(callee) {
			symbolNode = callee
		} else if coreresource.IsAccess(callee) && ast.IsPropertyAccessExpression(callee) {
			symbolNode = callee.Name()
		}
		// getSymbolAtLocation of an element access expression is undefined.
		if symbolNode == nil {
			return false
		}
		symbol := scan.Checker.GetSymbolAtLocation(symbolNode)
		if symbol == nil {
			return false
		}
		for _, declaration := range symbol.Declarations {
			if ast.GetSourceFileOfNode(declaration) != scan.SourceFile {
				continue
			}
			callers[declaration] = append(callers[declaration], node)
		}
		return false
	}, nil)
	visited := map[*ast.Node]bool{}
	// A set visited while it grows: calls added below are visited too.
	for index := 0; index < len(sites); index++ {
		owner := coreboundary.ExecutedOwner(sites[index])
		if owner == nil || visited[owner] {
			continue
		}
		visited[owner] = true
		var declaration *ast.Node
		if named := coreboundary.NamedFunction(owner); named != nil {
			declaration = named.Declaration
		}
		if declaration == nil {
			if member := coreboundary.MemberOf(owner); member != nil {
				declaration = member.Member
			}
		}
		if declaration == nil {
			continue
		}
		for _, call := range callers[declaration] {
			if !changes.Has(call) {
				changes.Add(call)
				sites = append(sites, call)
			}
		}
	}
	return sites
}

func statementIn(block *ast.Node, node *ast.Node) *ast.Node {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		return tsx.Parent(ancestor) == block && ast.IsStatement(ancestor)
	})
}

func completedModuleSetup(change *ast.Node) bool {
	if !ast.IsCallExpression(change) || len(tsx.Arguments(change)) != 1 || !ast.IsStringLiteralLike(tsx.Arguments(change)[0]) {
		return false
	}
	statement := tsx.Parent(change)
	if !ast.IsExpressionStatement(statement) || !ast.IsSourceFile(tsx.Parent(statement)) {
		return false
	}
	// Hoisted function declarations have no execution here. Any other preceding statement may have started work.
	for _, earlier := range tsx.Statements(tsx.Parent(statement)) {
		if earlier == statement {
			return true
		}
		if !ast.IsImportDeclaration(earlier) &&
			!ast.IsFunctionDeclaration(earlier) &&
			!ast.IsTypeAliasDeclaration(earlier) &&
			!ast.IsInterfaceDeclaration(earlier) {
			return false
		}
	}
	return false
}

// Prove that an operation has finished in an earlier sibling statement of this execution scope.
func precedes(first *ast.Node, second *ast.Node, otherOperation *ast.Node) bool {
	block := tsx.FindAncestor(first, func(node *ast.Node) bool {
		return (ast.IsBlock(node) || ast.IsSourceFile(node)) && node.Pos() <= second.Pos() && node.End() >= second.End()
	})
	if block == nil {
		return false
	}
	// A change after the write can precede the next write when the read lives outside the loop, and vice versa.
	for parent := block; parent != nil; parent = tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			break
		}
		if ast.IsIterationStatement(parent, false) &&
			(otherOperation.Pos() < parent.Pos() ||
				otherOperation.End() > parent.End() ||
				ast.GetSourceFileOfNode(otherOperation) != ast.GetSourceFileOfNode(parent)) {
			return false
		}
	}
	firstStep := statementIn(block, first)
	secondStep := statementIn(block, second)
	return firstStep != nil && secondStep != nil && firstStep.End() <= secondStep.Pos()
}

// readCall is the optional fourth argument; nil when omitted.
func stableDirectoryBetween(read *ast.Node, write *ast.Node, changes []*ast.Node, readCall *ast.Node) bool {
	if len(changes) == 0 {
		return true
	}
	readOwner := coreboundary.ExecutedOwner(read)
	writeOwner := coreboundary.ExecutedOwner(write)
	for _, change := range changes {
		owner := coreboundary.ExecutedOwner(change)
		// The reader's body is checked at the read itself. Its projected call can include work done before that read.
		if change == readCall {
			continue
		}
		if owner == readOwner && precedes(change, read, write) {
			continue
		}
		otherOperation := read
		if readCall != nil {
			otherOperation = readCall
		}
		if owner == writeOwner && precedes(write, change, otherOperation) {
			continue
		}
		if readCall != nil && owner == writeOwner && precedes(change, readCall, write) {
			continue
		}
		if owner == readOwner || owner == writeOwner || owner == nil {
			return false
		}
	}
	return true
}
