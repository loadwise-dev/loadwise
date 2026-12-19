// Port of lib/reliability/short-write.ts.
package coresignal

import (
	"math"
	"strings"
	"sync"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreboundary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontextunit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

type writeDispatch struct {
	context          *rule.Context
	strictNullChecks bool
	otherHandleUses  func() map[*ast.Node]bool
	changedWriteSync func() bool
	changedOpen      func() bool
}

const maxBufferBaseEdges = 128

var bufferTypes = rule.NewKey[map[*checker.Type]bool]("R-rel-core-signal.bufferTypes")

func proveByteBuffer(valueType *checker.Type, context *rule.Context) bool {
	type pendingBase struct {
		candidate *checker.Type
		depth     int
	}
	pending := []pendingBase{{valueType, 0}}
	visited := map[*checker.Type]bool{valueType: true}
	remainingEdges := maxBufferBaseEdges
	// Check shallow bases first and cap the edges examined even when a type has many direct bases.
	for i := 0; i < len(pending); i++ {
		candidate, depth := pending[i].candidate, pending[i].depth
		symbol := candidate.Symbol()
		if symbol == nil || len(symbol.Declarations) == 0 {
			continue
		}
		hasBaseDeclaration := false
		for _, node := range symbol.Declarations {
			if symbol.Name == "Uint8Array" && reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(node)) {
				return true
			}
			if ast.IsClassDeclaration(node) || ast.IsInterfaceDeclaration(node) {
				hasBaseDeclaration = true
			}
		}
		if remainingEdges == 0 || depth+1 >= coreboundary.MaxDepth || !hasBaseDeclaration {
			continue
		}
		// TypeScript also resolves bases on instantiated references. The Go checker
		// keeps those bases on the declaration target (for example, Buffer<T>).
		if candidate.Flags()&checker.TypeFlagsObject != 0 && candidate.ObjectFlags()&checker.ObjectFlagsReference != 0 {
			candidate = candidate.Target()
		}
		for _, base := range context.Checker.GetBaseTypes(candidate) {
			if remainingEdges == 0 {
				break
			}
			remainingEdges--
			if visited[base] {
				continue
			}
			visited[base] = true
			pending = append(pending, pendingBase{base, depth + 1})
		}
	}
	return false
}

func byteBuffer(valueType *checker.Type, context *rule.Context) bool {
	known := bufferTypes.InProgram(context.Program, func() map[*checker.Type]bool {
		return make(map[*checker.Type]bool)
	})
	if cached, ok := known[valueType]; ok {
		return cached
	}
	result := proveByteBuffer(valueType, context)
	known[valueType] = result
	return result
}

type nodeFileKind string

const (
	descriptor nodeFileKind = "descriptor"
	handle     nodeFileKind = "handle"
)

var writableFlags = jsre.MustCompile(`^(?:[aw]x?\+?|r\+)$`, "")

func writableNodeFile(expression *ast.Node, scan *writeDispatch, kind nodeFileKind) bool {
	typeChecker := scan.context.Checker
	receiver := sharedmisc.UnwrapExpression(expression)
	if receiver == nil || !ast.IsIdentifier(receiver) {
		return false
	}
	origin := sharedmisc.UnwrapExpression(sharedmisc.ConstInitializer(receiver, typeChecker))
	if kind == handle {
		if origin == nil || !ast.IsAwaitExpression(origin) {
			return false
		}
		origin = sharedmisc.UnwrapExpression(tsx.Unreparse(origin.Expression()))
	}
	if origin == nil || !ast.IsCallExpression(origin) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(origin.Expression()))
	opened := coreboundary.ExportOf(callee, typeChecker)
	args := tsx.Arguments(origin)
	if len(args) < 2 {
		return false
	}
	flags := sharedmisc.UnwrapExpression(tsx.Unreparse(args[1]))
	if flags == nil || !ast.IsStringLiteralLike(flags) || !writableFlags.Test(flags.Text()) || opened == nil {
		return false
	}
	if kind == descriptor {
		return opened.Module == "fs" && opened.Name == "openSync"
	}
	return opened.Module == "fs/promises" && opened.Name == "open" && (!coreresource.IsAccess(callee) || !scan.changedOpen())
}

func neverReturns(expression *ast.Node, scan *writeDispatch) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if value == nil {
		return false
	}
	call := value
	if ast.IsAwaitExpression(value) {
		call = sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
	}
	// Without strict null checking both compilers erase the undefined result of a skipped call.
	return ast.IsCallExpression(call) && (scan.strictNullChecks || !ast.IsOptionalChain(call)) &&
		scan.context.Checker.GetTypeAtLocation(value).Flags()&checker.TypeFlagsNever != 0
}

func isStraightLine(block *ast.Node, scan *writeDispatch, checked map[*ast.Node]bool) bool {
	if saved, ok := checked[block]; ok {
		return saved
	}
	straight := func() bool {
		for _, statement := range tsx.Statements(block) {
			switch statement.Kind {
			case ast.KindExpressionStatement:
				if neverReturns(tsx.Unreparse(statement.Expression()), scan) {
					return false
				}
			case ast.KindVariableStatement:
				for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
					if neverReturns(tsx.Unreparse(declaration.Initializer()), scan) {
						return false
					}
				}
			case ast.KindEmptyStatement:
			default:
				return false
			}
		}
		return true
	}
	result := straight()
	checked[block] = result
	return result
}

func assignedInCondition(condition, chunk *ast.Node, typeChecker *checker.Checker) bool {
	test := sharedmisc.UnwrapExpression(condition)
	if !ast.IsBinaryExpression(test) {
		return false
	}
	assignment := test
	if test.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		assignment = sharedmisc.UnwrapExpression(tsx.Unreparse(test.AsBinaryExpression().Left))
	}
	if !ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(chunk)
	return symbol != nil && typeChecker.GetSymbolAtLocation(tsx.Unreparse(assignment.AsBinaryExpression().Left)) == symbol
}

func isLoopChunk(statement, chunk *ast.Node, scan *writeDispatch, checked map[*ast.Node]bool) bool {
	body := tsx.Parent(statement)
	loop := body
	if ast.IsBlock(body) {
		loop = tsx.Parent(body)
	}
	if !ast.IsForOfStatement(loop) && !ast.IsForStatement(loop) && !ast.IsWhileStatement(loop) {
		return false
	}
	if ast.IsBlock(body) && !isStraightLine(body, scan, checked) {
		return false
	}
	typeChecker := scan.context.Checker
	if !ast.IsForOfStatement(loop) {
		var condition *ast.Node
		if ast.IsForStatement(loop) {
			condition = tsx.Unreparse(loop.AsForStatement().Condition)
		} else {
			condition = tsx.Unreparse(loop.Expression())
		}
		if condition != nil && coresyntaxast.StaticFalsy(condition, typeChecker) {
			return false
		}
		if condition != nil && ast.IsIdentifier(chunk) && assignedInCondition(condition, chunk, typeChecker) {
			return true
		}
		// A constant outside the loop may be a fixed buffer rather than the next chunk.
		value := chunk
		if ast.IsIdentifier(chunk) {
			value = sharedmisc.ConstInitializer(chunk, typeChecker)
		}
		if value == nil || value.Pos() < loop.Statement().Pos() || value.End() > loop.Statement().End() {
			return false
		}
		return ast.IsCallExpression(value) || (ast.IsElementAccessExpression(value) &&
			!ast.IsNumericLiteral(tsx.Unreparse(value.AsElementAccessExpression().ArgumentExpression)))
	}
	initializer := tsx.Unreparse(loop.Initializer())
	if !ast.IsVariableDeclarationList(initializer) || !ast.IsIdentifier(chunk) {
		return false
	}
	if initializer.Flags&ast.NodeFlagsBlockScoped != ast.NodeFlagsConst {
		return false
	}
	bindings := initializer.AsVariableDeclarationList().Declarations.Nodes
	if len(bindings) == 0 || !ast.IsIdentifier(bindings[0].Name()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(bindings[0].Name())
	return symbol != nil && typeChecker.GetSymbolAtLocation(chunk) == symbol
}

func isDirectHandleUse(reference *ast.Node) bool {
	receiver := coreboundary.Outermost(reference)
	member := tsx.Parent(receiver)
	if !coreresource.IsAccess(member) || tsx.Unreparse(member.Expression()) != receiver {
		return false
	}
	accessed := coreboundary.Outermost(member)
	call := tsx.Parent(accessed)
	name, _ := coresyntaxast.StaticMemberName(member)
	return (name == "write" || name == "close") && ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == accessed
}

func collectOtherHandleUses(sourceFile *ast.SourceFile, typeChecker *checker.Checker) map[*ast.Node]bool {
	names := map[string]bool{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsVariableDeclaration(node) || !ast.IsIdentifier(node.Name()) {
			return false
		}
		initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Initializer()))
		if initializer != nil && ast.IsAwaitExpression(initializer) {
			names[node.Name().Text()] = true
		}
		return false
	}, nil)
	otherUses := map[*ast.Node]bool{}
	// These local const bindings can only be referenced within their declaring block. Index uses
	// of all candidates together and let each write query the binding once.
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || !names[node.Text()] || isDirectHandleUse(node) {
			return false
		}
		if symbol := sharedmisc.SymbolOf(node, typeChecker); symbol != nil {
			for _, declaration := range symbol.Declarations {
				if ast.IsVariableDeclaration(declaration) && declaration.Name() != node {
					otherUses[declaration] = true
				}
			}
		}
		return false
	}, nil)
	return otherUses
}

func hasModuleMemberAssignment(sourceFile *ast.SourceFile, typeChecker *checker.Checker, module, name string) bool {
	changed := false
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !coreresource.IsAccess(node) {
			return false
		}
		if member, _ := coresyntaxast.StaticMemberName(node); member == name && ast.IsAssignmentTarget(node) {
			exported := coreboundary.ExportOf(node, typeChecker)
			changed = exported != nil && exported.Module == module
		}
		return changed
	}, nil)
	return changed
}

func hasLocalHandleDispatch(expression *ast.Node, scan *writeDispatch) bool {
	receiver := sharedmisc.UnwrapExpression(expression)
	if !ast.IsIdentifier(receiver) || !writableNodeFile(receiver, scan, handle) {
		return false
	}
	symbol := scan.context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	return !scan.otherHandleUses()[declaration]
}

func isByteRange(args []*ast.Node, typeChecker *checker.Checker) bool {
	var values [3]*ast.Node
	if len(args) > len(values) {
		return false
	}
	for index, arg := range args {
		values[index] = tsx.Unreparse(arg)
		if ast.IsSpreadElement(values[index]) {
			return false
		}
	}
	offset, length, position := values[0], values[1], values[2]
	numeric := func(value *ast.Node) bool {
		if value == nil {
			return true
		}
		argument := sharedmisc.UnwrapExpression(value)
		if ast.IsNumericLiteral(argument) {
			const maxSafeInteger = 1<<53 - 1
			number, valid := jskit.ToNumber(argument.Text())
			return valid && math.Trunc(number) == number && math.Abs(number) <= maxSafeInteger &&
				(value != length || number > 0)
		}
		if ast.IsPrefixUnaryExpression(argument) && argument.AsPrefixUnaryExpression().Operator == ast.KindMinusToken {
			return false
		}
		return typeChecker.GetTypeAtLocation(value).Flags()&checker.TypeFlagsNumberLike != 0
	}
	return numeric(offset) && numeric(length) && ((position != nil && position.Kind == ast.KindNullKeyword) || numeric(position))
}

func isNodeWrite(call *ast.Node, awaited bool, scan *writeDispatch) bool {
	args := tsx.Arguments(call)
	typeChecker := scan.context.Checker
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if awaited {
		if !coreresource.IsAccess(callee) {
			return false
		}
		name, _ := coresyntaxast.StaticMemberName(callee)
		return name == "write" && isByteRange(args[min(1, len(args)):], typeChecker) &&
			hasLocalHandleDispatch(tsx.Unreparse(callee.Expression()), scan)
	}
	target := coreboundary.ExportOf(callee, typeChecker)
	return target != nil && target.Module == "fs" && target.Name == "writeSync" &&
		isByteRange(args[min(2, len(args)):], typeChecker) &&
		len(args) > 0 && writableNodeFile(tsx.Unreparse(args[0]), scan, descriptor) &&
		(!coreresource.IsAccess(callee) || !scan.changedWriteSync())
}

func discardedChunk(statement *ast.Node, scan *writeDispatch, checked map[*ast.Node]bool) bool {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(statement.Expression()))
	awaited := ast.IsAwaitExpression(value)
	call := value
	chunkIndex := 1
	if awaited {
		call = sharedmisc.UnwrapExpression(tsx.Unreparse(value.Expression()))
		chunkIndex = 0
	}
	if !ast.IsCallExpression(call) {
		return false
	}
	args := tsx.Arguments(call)
	if chunkIndex >= len(args) {
		return false
	}
	chunk := sharedmisc.UnwrapExpression(tsx.Unreparse(args[chunkIndex]))
	if chunk == nil || !isLoopChunk(statement, chunk, scan, checked) {
		return false
	}
	return isNodeWrite(call, awaited, scan) && byteBuffer(scan.context.Checker.GetTypeAtLocation(chunk), scan.context)
}

func CheckDiscardedWriteCounts(context *rule.Context, file string, strictNullChecks bool) []*rule.Finding {
	sourceFile := context.File
	if (!strings.Contains(sourceFile.Text(), "writeSync") && !strings.Contains(sourceFile.Text(), "open")) ||
		coreresource.IsIgnoredSource(context.FS(), sourceFile, file) {
		return []*rule.Finding{}
	}
	scan := &writeDispatch{
		context:          context,
		strictNullChecks: strictNullChecks,
		otherHandleUses: sync.OnceValue(func() map[*ast.Node]bool {
			return collectOtherHandleUses(sourceFile, context.Checker)
		}),
		changedWriteSync: sync.OnceValue(func() bool {
			return hasModuleMemberAssignment(sourceFile, context.Checker, "fs", "writeSync")
		}),
		changedOpen: sync.OnceValue(func() bool {
			return hasModuleMemberAssignment(sourceFile, context.Checker, "fs/promises", "open")
		}),
	}
	findings := []*rule.Finding{}
	checked := map[*ast.Node]bool{}
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if ast.IsExpressionStatement(node) && discardedChunk(node, scan, checked) {
			findings = append(findings, coreresource.FindingAt(
				sourceFile, file, node, "discarded-file-write-count",
				"This low-level write can transfer fewer bytes than requested. The loop discards the returned count and advances to the next chunk, which can lose data.",
			))
		}
		return false
	}, nil)
	return findings
}
