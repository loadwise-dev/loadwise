package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var predicates = map[string]bool{
	"every":         true,
	"filter":        true,
	"find":          true,
	"findIndex":     true,
	"findLast":      true,
	"findLastIndex": true,
	"some":          true,
}

type sourceWrites struct {
	bindings map[*ast.Symbol]bool
	// arrayMembers is keyed by a Node or a Symbol.
	arrayMembers          map[any]map[string]bool
	arrayFilterPatched    bool
	promiseAllPatched     bool
	globalPromiseProperty bool
	raceWritten           bool
	timerWritten          bool
	thenTargets           map[*ast.Symbol]bool
}

type getSourceWrites func(sourceFile *ast.SourceFile) *sourceWrites

var (
	sourceWritesByChecker = rule.NewKey[map[*ast.SourceFile]*sourceWrites]("R-rel-core-json-working.sourceWritesByChecker")
	aliasTargetsByChecker = rule.NewKey[map[*ast.Node]*ast.Node]("R-rel-core-json-working.aliasTargetsByChecker")
)

func constAliasTarget(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	start := unwrapped(expression)
	if !ast.IsIdentifier(start) {
		return start
	}
	targets := aliasTargetsByChecker.InChecker(typeChecker, func() map[*ast.Node]*ast.Node {
		return map[*ast.Node]*ast.Node{}
	})
	target := start
	visited := jskit.NewSet[*ast.Node]()
	for ast.IsIdentifier(target) {
		if visited.Has(target) {
			return target
		}
		if cached, found := targets[target]; found {
			target = cached
			break
		}
		initializer := sharedmisc.ConstInitializer(target, typeChecker)
		if initializer == nil {
			break
		}
		visited.Add(target)
		target = initializer
	}
	// Different call sites share initializer nodes. Cache that shared path instead of each occurrence.
	for _, alias := range visited.Values() {
		if alias != start {
			targets[alias] = target
		}
	}
	return target
}

// thisReceiverIdentity returns the receiver and, for a class member, "static" or "instance" ("" for none).
func thisReceiverIdentity(target *ast.Node) (*ast.Node, string) {
	child := target
	for parent := tsx.Parent(target); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsClassLike(parent) {
			staticMember := ast.IsClassStaticBlockDeclaration(child) ||
				(ast.CanHaveModifiers(child) && ast.HasSyntacticModifier(child, ast.ModifierFlagsStatic))
			if staticMember {
				return parent, "static"
			}
			return parent, "instance"
		}
		// Arrows inherit this. A non-class method or ordinary function binds its own this.
		if ast.IsFunctionLike(parent) && !ast.IsArrowFunction(parent) && !ast.IsClassLike(parent.Parent) {
			return parent, ""
		}
	}
	return ast.GetSourceFileOfNode(target).AsNode(), ""
}

// arrayMemberKey is the `{ receiver, path }` object of arrayMemberIdentity; receiver is a Node or a Symbol.
type arrayMemberKey struct {
	receiver any
	path     string
}

// arrayMemberIdentity returns nil where the TS returns undefined.
func arrayMemberIdentity(expression *ast.Node, name string, typeChecker *checker.Checker) *arrayMemberKey {
	target := constAliasTarget(expression, typeChecker)
	// Static paths distinguish unrelated members on the same object and normalize dot and bracket access.
	visited := jskit.NewSet[*ast.Node]()
	path := []string{name}
	for ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target) {
		member, hasMember := coresyntaxast.StaticMemberName(target)
		if !hasMember || member == "" || visited.Has(target) {
			return nil
		}
		visited.Add(target)
		path = append(path, member)
		target = constAliasTarget(target.Expression(), typeChecker)
	}
	if target.Kind == ast.KindThisKeyword {
		receiver, classSide := thisReceiverIdentity(target)
		if classSide != "" {
			path = append(path, classSide)
		}
		return &arrayMemberKey{receiver: receiver, path: jskit.JSONStringify(path)}
	}
	var receiver any = target
	if ast.IsIdentifier(target) {
		if symbol := typeChecker.GetSymbolAtLocation(target); symbol != nil {
			receiver = symbol
		}
	}
	return &arrayMemberKey{receiver: receiver, path: jskit.JSONStringify(path)}
}

// recordPromiseWrite: hasName is false where the TS name is undefined.
func recordPromiseWrite(writes *sourceWrites, receiver *ast.Node, name string, hasName bool, typeChecker *checker.Checker) {
	if !hasName || name == "filter" {
		target := constAliasTarget(receiver, typeChecker)
		if member, _ := coresyntaxast.StaticMemberName(target); member == "prototype" &&
			coresyntaxast.IsUnshadowedGlobal(constAliasTarget(expressionOf(target), typeChecker), "Array", typeChecker) {
			writes.arrayFilterPatched = true
		}
	}
	if (!hasName || name == "all") && coresyntaxast.IsUnshadowedGlobal(constAliasTarget(receiver, typeChecker), "Promise", typeChecker) {
		writes.promiseAllPatched = true
	}
	if !hasName {
		return
	}
	if name == "Promise" || name == "setTimeout" {
		if !coresyntaxast.IsUnshadowedGlobal(constAliasTarget(receiver, typeChecker), "globalThis", typeChecker) {
			return
		}
		if name == "Promise" {
			writes.globalPromiseProperty = true
		} else {
			writes.timerWritten = true
		}
	} else if name == "then" {
		symbol := typeChecker.GetSymbolAtLocation(constAliasTarget(receiver, typeChecker))
		if symbol != nil {
			writes.thenTargets[symbol] = true
		}
	} else if name == "race" {
		target := constAliasTarget(receiver, typeChecker)
		if writes.raceWritten {
			return
		}
		if coresyntaxast.IsUnshadowedGlobal(target, "Promise", typeChecker) {
			writes.raceWritten = true
			return
		}
		property := typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(target), "race")
		if property == nil {
			return
		}
		for _, declaration := range property.Declarations {
			if ast.IsInterfaceDeclaration(declaration.Parent) &&
				declaration.Parent.Name().Text() == "PromiseConstructor" &&
				rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
				writes.raceWritten = true
				return
			}
		}
	}
}

func recordPropertyCall(call *ast.Node, writes *sourceWrites, typeChecker *checker.Checker) {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 || !ast.IsPropertyAccessExpression(expressionOf(call)) {
		return
	}
	callee := expressionOf(call)
	method := callee.Name().Text()
	receiver := expressionOf(callee)
	if method == "assign" && coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker) {
		for _, source := range arguments[1:] {
			if !ast.IsObjectLiteralExpression(source) {
				recordPromiseWrite(writes, arguments[0], "", false, typeChecker)
				continue
			}
			for _, property := range source.Properties() {
				name, hasName := coresyntaxast.StaticPropertyName(property.Name(), nil)
				recordPromiseWrite(writes, arguments[0], name, hasName, typeChecker)
			}
		}
	} else if (method == "defineProperty" && coresyntaxast.IsUnshadowedGlobal(receiver, "Object", typeChecker)) ||
		(method == "set" && coresyntaxast.IsUnshadowedGlobal(receiver, "Reflect", typeChecker)) {
		key := unwrapped(arguments[1])
		if ast.IsStringLiteralLike(key) {
			recordPromiseWrite(writes, arguments[0], key.Text(), true, typeChecker)
		}
	}
}

func sourceWriteLookup(typeChecker *checker.Checker) getSourceWrites {
	writtenByFile := sourceWritesByChecker.InChecker(typeChecker, func() map[*ast.SourceFile]*sourceWrites {
		return map[*ast.SourceFile]*sourceWrites{}
	})
	return func(sourceFile *ast.SourceFile) *sourceWrites {
		if cached, found := writtenByFile[sourceFile]; found {
			return cached
		}
		// Textual order cannot establish runtime order across callbacks; any matching write makes the built-in uncertain.
		writes := &sourceWrites{
			bindings:     map[*ast.Symbol]bool{},
			arrayMembers: map[any]map[string]bool{},
			thenTargets:  map[*ast.Symbol]bool{},
		}
		relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
			if ast.IsCallExpression(node) {
				recordPropertyCall(node, writes, typeChecker)
				return false
			}
			if ast.IsIdentifier(node) {
				if !ast.IsAssignmentTarget(node) {
					return false
				}
				if coresyntaxast.IsUnshadowedGlobal(node, "setTimeout", typeChecker) {
					writes.timerWritten = true
				}
				parent := tsx.Parent(node)
				var symbol *ast.Symbol
				if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == node {
					symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
				} else {
					symbol = typeChecker.GetSymbolAtLocation(node)
				}
				if symbol != nil {
					writes.bindings[symbol] = true
				}
			} else if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
				name, hasName := coresyntaxast.StaticMemberName(node)
				if !hasName || name == "" || !ast.IsAssignmentTarget(node) {
					return false
				}
				recordPromiseWrite(writes, expressionOf(node), name, true, typeChecker)
				if !predicates[name] {
					return false
				}
				key := arrayMemberIdentity(expressionOf(node), name, typeChecker)
				if key == nil {
					return false
				}
				members := writes.arrayMembers[key.receiver]
				if members == nil {
					members = map[string]bool{}
				}
				members[key.path] = true
				writes.arrayMembers[key.receiver] = members
			}
			return false
		}, nil)
		writtenByFile[sourceFile] = writes
		return writes
	}
}
