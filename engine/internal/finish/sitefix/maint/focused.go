package maint

import (
	"crypto/sha256"
	"encoding/hex"
	"math"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Removes a proven `.only` modifier from a direct test-runner call.

// runnerReference is RunnerReference: a binding, or one of the names 'node-test', 'node-suite', 'vitest:test',
// 'vitest:suite', 'vitest-module', 'node-test.describe', 'node-test.suite' and 'node-test-object'.
type runnerReference struct {
	symbol *ast.Symbol
	name   string
}

func (reference runnerReference) valid() bool { return reference.symbol != nil || reference.name != "" }

func namedRunner(name string) runnerReference { return runnerReference{name: name} }

type runnerEscapes struct {
	bindings          map[runnerReference]bool
	suiteReplacements map[string]float64
}

var registrationMembers = map[string]bool{
	"test": true, "it": true, "describe": true, "suite": true, "only": true, "skip": true, "todo": true,
	"concurrent": true, "sequential": true, "each": true, "fails": true,
}

func skipOuter(node *ast.Node) *ast.Node { return ast.SkipOuterExpressions(node, ast.OEKAll) }

func isOuter(node *ast.Node) bool { return ast.IsOuterExpression(node, ast.OEKAll) }

func referenceBinding(node *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if ast.IsIdentifier(node) {
		owner := node.Parent
		if owner != nil && owner.Kind == ast.KindExportSpecifier {
			return typeChecker.GetExportSpecifierLocalTargetSymbol(owner)
		}
		if owner != nil && owner.Kind == ast.KindShorthandPropertyAssignment {
			return typeChecker.GetShorthandAssignmentValueSymbol(owner)
		}
		return typeChecker.GetSymbolAtLocation(node)
	}
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) || isOuter(node) {
		return referenceBinding(node.Expression(), typeChecker)
	}
	return nil
}

func isDirectExport(declaration *ast.Node) bool {
	if declaration == nil || !ast.IsVariableDeclaration(declaration) {
		return false
	}
	statement := declaration.Parent.Parent
	return statement != nil && statement.Kind == ast.KindVariableStatement &&
		tsx.HasModifier(statement, ast.KindExportKeyword)
}

// memberName is false where the TS returns undefined.
func memberName(node *ast.Node) (string, bool) {
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text(), true
	}
	if ast.IsElementAccessExpression(node) {
		if argument := node.AsElementAccessExpression().ArgumentExpression; ast.IsStringLiteralLike(argument) {
			return argument.Text(), true
		}
	}
	return "", false
}

func nodeSuiteSlot(name string, named bool) string {
	if named && (name == "describe" || name == "suite") {
		return "node-test." + name
	}
	return ""
}

func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

func earlierConstInitializer(binding *ast.Symbol, typeChecker *checker.Checker) *ast.Node {
	declaration := binding.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil ||
		!ast.IsVariableDeclarationList(declaration.Parent) || declaration.Parent.LoadFlags()&ast.NodeFlagsConst == 0 {
		return nil
	}
	origin := firstDeclaration(referenceBinding(declaration.Initializer(), typeChecker))
	// Earlier declarations keep this proof local, and each step in a chain moves backward.
	if origin != nil && ast.GetSourceFileOfNode(origin) == ast.GetSourceFileOfNode(declaration) && origin.Pos() < declaration.Pos() {
		return declaration.Initializer()
	}
	return nil
}

func runnerReferenceOf(node *ast.Node, typeChecker *checker.Checker) runnerReference {
	reference := skipOuter(node)
	suiteSlot := ""
	var firstMember *string
	wholeObject := true
	for {
		if ast.IsPropertyAccessExpression(reference) || ast.IsElementAccessExpression(reference) {
			name, named := memberName(reference)
			if named {
				firstMember = &name
			} else {
				firstMember = nil
			}
			// test.test and test.it are self-aliases. Otherwise the member closest to the runner determines its kind.
			if !named || (name != "test" && name != "it") {
				suiteSlot = nodeSuiteSlot(name, named)
				wholeObject = false
			}
			reference = skipOuter(reference.Expression())
			continue
		}
		if ast.IsCallExpression(reference) {
			if module, ok := quality.RequiredRunnerModuleCall(reference, typeChecker); ok && module == "node:test" {
				return nodeTestRunner(suiteSlot, wholeObject)
			}
		}
		binding := referenceBinding(reference, typeChecker)
		if binding == nil {
			return runnerReference{}
		}
		if initializer := earlierConstInitializer(binding, typeChecker); initializer != nil {
			reference = skipOuter(initializer)
			continue
		}
		identity := runnerReference{symbol: binding}
		if name := quality.NodeTestImportIdentity(binding, typeChecker); name != "" {
			identity = namedRunner(name)
		} else if name := quality.VitestRunnerImportIdentity(binding, firstMember, typeChecker); name != "" {
			identity = namedRunner(name)
		}
		if identity.name != "node-test" {
			return identity
		}
		return nodeTestRunner(suiteSlot, wholeObject)
	}
}

// nodeTestRunner is what a reference that reaches node:test stands for, given the members read on the way.
func nodeTestRunner(suiteSlot string, wholeObject bool) runnerReference {
	if suiteSlot != "" {
		return namedRunner(suiteSlot)
	}
	if wholeObject {
		return namedRunner("node-test-object")
	}
	return namedRunner("node-test")
}

func runnerIdentity(reference runnerReference) runnerReference {
	switch reference.name {
	case "node-test-object":
		return namedRunner("node-test")
	case "node-test.describe", "node-test.suite":
		return namedRunner("node-suite")
	}
	return reference
}

func isRegistrationMember(node *ast.Node) bool {
	name, named := memberName(node)
	return named && registrationMembers[name]
}

// registrationReference climbs `parent.expression === node` through outer expressions and registration members, the
// only parents with an expression that continue the climb.
func registrationReference(node *ast.Node) *ast.Node {
	owner := node.Parent
	if owner != nil && (isOuter(owner) || ast.IsPropertyAccessExpression(owner) || ast.IsElementAccessExpression(owner)) &&
		owner.Expression() == node && (isOuter(owner) || isRegistrationMember(owner)) {
		return registrationReference(owner)
	}
	return node
}

func isLocalRequireBinding(node *ast.Node) bool {
	if !ast.IsVariableDeclaration(node) || isDirectExport(node) || node.Parent.LoadFlags()&ast.NodeFlagsConst == 0 {
		return false
	}
	name := node.Name()
	if ast.IsIdentifier(name) {
		return true
	}
	if !ast.IsObjectBindingPattern(name) {
		return false
	}
	for _, element := range name.AsBindingPattern().Elements.Nodes {
		if !ast.IsIdentifier(element.Name()) || element.AsBindingElement().DotDotDotToken != nil {
			return false
		}
	}
	return true
}

func isTrackedUse(node *ast.Node, use *ast.Node, runner runnerReference, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(node) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(node); symbol != nil && slices.Contains(symbol.Declarations, node.Parent) {
			declaration = node.Parent
		}
		if node.Parent.Kind == ast.KindExportSpecifier {
			return false
		}
		if node.Parent.Kind != ast.KindShorthandPropertyAssignment && ast.GetNameOfDeclaration(declaration) == node {
			return !isDirectExport(declaration)
		}
	}
	owner := use.Parent
	if ast.IsCallExpression(owner) && owner.Expression() == use {
		return true
	}
	if ast.IsCallExpression(node) && skipOuter(use) == node {
		return ast.IsExpressionStatement(owner) || isLocalRequireBinding(owner)
	}
	// Follow direct const aliases only, leaving storage and passed values outside the proof.
	return ast.IsVariableDeclaration(owner) && !isDirectExport(owner) && owner.Initializer() == use &&
		(skipOuter(use) == node || runner.name == "node-test-object") &&
		runnerReferenceOf(owner.Name(), typeChecker) == runner
}

func capturedChangedSuite(receiver *ast.Node, typeChecker *checker.Checker, replacements map[string]float64) bool {
	// Qualified references always read the current slot. A destructured CommonJS import reads once.
	declaration := firstDeclaration(referenceBinding(receiver, typeChecker))
	if declaration == nil || !ast.IsBindingElement(declaration) {
		return false
	}
	name := declaration.PropertyNameOrName()
	slot := ""
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) {
		slot = nodeSuiteSlot(name.Text(), true)
	}
	replacement, replaced := replacements[slot]
	if slot == "" || !replaced {
		return false
	}
	capture := tsx.FindAncestor(declaration, func(candidate *ast.Node) bool { return candidate.Kind == ast.KindVariableStatement })
	return capture == nil || capture.Parent.Kind != ast.KindSourceFile || float64(capture.End()) > replacement
}

func (r *run) escapesOf(source *ast.SourceFile, typeChecker *checker.Checker) *runnerEscapes {
	state := r.fileState(source)
	if state.focused != nil {
		return state.focused
	}
	escaped := &runnerEscapes{bindings: map[runnerReference]bool{}, suiteReplacements: map[string]float64{}}
	maintanalysis.WalkNodes(source.AsNode(), func(node *ast.Node) {
		if !ast.IsIdentifier(node) {
			if !ast.IsCallExpression(node) {
				return
			}
			if module, ok := quality.RequiredRunnerModuleCall(node, typeChecker); !ok || module != "node:test" {
				return
			}
		}
		use := registrationReference(node)
		member := skipOuter(use)
		changesMember := ast.IsAssignmentTarget(use) || use.Parent.Kind == ast.KindDeleteExpression
		// Assigning to test.describe changes a member of test; test.describe.only changes the suite runner.
		target := use
		if changesMember && (ast.IsPropertyAccessExpression(member) || ast.IsElementAccessExpression(member)) {
			target = member.Expression()
		}
		runner := runnerReferenceOf(target, typeChecker)
		if !runner.valid() || isTrackedUse(node, use, runner, typeChecker) {
			return
		}
		escaped.bindings[runnerIdentity(runner)] = true
		if runner.name != "node-test-object" {
			return
		}
		// Passing the callable object exposes the original suite runner. Replacing a slot affects calls through that
		// slot while a previously destructured suite keeps its original value.
		if !changesMember {
			escaped.bindings[namedRunner("node-suite")] = true
			return
		}
		replaced := nodeSuiteSlot(memberName(member))
		if replaced == "" {
			return
		}
		statement := use.Parent.Parent
		// Only a direct top-level replacement has a known order relative to a top-level capture.
		position := 0.0
		if statement != nil && ast.IsExpressionStatement(statement) && statement.Parent == source.AsNode() {
			position = float64(use.Pos())
		}
		previous, seen := escaped.suiteReplacements[replaced]
		if !seen {
			previous = math.Inf(1)
		}
		escaped.suiteReplacements[replaced] = math.Min(position, previous)
	})
	state.focused = escaped
	return escaped
}

func (r *run) runnerEscapes(receiver *ast.Node, source *ast.SourceFile) bool {
	typeChecker := r.originalChecker(source)
	if typeChecker == nil {
		return true
	}
	reference := runnerReferenceOf(receiver, typeChecker)
	if !reference.valid() {
		return true
	}
	identity := runnerIdentity(reference)
	escaped := r.escapesOf(source, typeChecker)
	if escaped.bindings[identity] {
		return true
	}
	if reference.name == "node-test.describe" || reference.name == "node-test.suite" {
		if _, replaced := escaped.suiteReplacements[reference.name]; replaced {
			return true
		}
	}
	if identity.name == "node-suite" && capturedChangedSuite(receiver, typeChecker, escaped.suiteReplacements) {
		return true
	}
	return (identity.name == "vitest:test" || identity.name == "vitest:suite") && escaped.bindings[namedRunner("vitest-module")]
}

// sourceHash is fix-source-snapshot.ts sourceHash.
func sourceHash(texts []string) string {
	hash := sha256.New()
	for _, source := range texts {
		text := strings.TrimPrefix(source, "\uFEFF")
		hash.Write([]byte(jskit.NumberToString(float64(tsx.UTF16Len(text))) + ":"))
		hash.Write([]byte(text))
	}
	return hex.EncodeToString(hash.Sum(nil))
}

func (r *run) focusedTest(input sitefix.Input) *sitefix.Result {
	file, ok := input.Finding.Get("file").(string)
	if !ok || input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	findingStart := start(input.Node)
	modifier := tsx.FindAncestor(input.Node, func(candidate *ast.Node) bool {
		return start(candidate) == findingStart && quality.IsDirectFocusedTestModifier(candidate)
	})
	if modifier == nil || slice(source.Text(), modifier.Expression().End(), modifier.End()) != ".only" {
		return nil
	}
	if r.runnerEscapes(modifier.Expression(), source) {
		return nil
	}
	state := r.fileState(source)
	if state.hash == "" {
		state.hash = sourceHash([]string{source.Text()})
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: modifier.Expression().End(), End: modifier.End()}},
		SourceSnapshot: jsv.NewObject(jsv.Member{Key: "files", Value: []any{file}}, jsv.Member{Key: "hash", Value: state.hash}),
		Note:           "This test or suite will run with the other selected tests.",
	}
}
