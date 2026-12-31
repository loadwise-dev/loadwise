package taintpath

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Request data a function reads without receiving it as a parameter.

// NextHeadersCall is the request's cookies or headers read through `cookies()` or `headers()` of next/headers, nil for
// another call.
func NextHeadersCall(call *ast.Node, typeChecker *checker.Checker) *model.ParameterSource {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsIdentifier(callee) {
		return nil
	}
	binding := securitybindings.ImportedFrom(callee, typeChecker)
	if binding == nil || binding.Module != "next/headers" || binding.Exported == nil {
		return nil
	}
	switch *binding.Exported {
	case "cookies":
		return &model.ParameterSource{Container: sourceContainers().nextCookies, Label: nodeText(call)}
	case "headers":
		return &model.ParameterSource{Container: sourceContainers().nextHeaders, Label: nodeText(call)}
	}
	return nil
}

const maxEggBaseClasses = 4

// EggInstance is `this` inside an Egg.js controller or service, whose `ctx` is the Koa context of the request; nil for
// another class.
func EggInstance(class *ast.Node, typeChecker *checker.Checker) *model.TaintContainer {
	for range maxEggBaseClasses {
		if class == nil || !ast.IsClassLike(class) {
			return nil
		}
		heritage := ast.GetExtendsHeritageClauseElement(class)
		if heritage == nil {
			return nil
		}
		base := ast.SkipOuterExpressions(tsx.Unreparse(heritage.Expression()), ast.OEKAll)
		// `const Controller = require('egg').Controller` is a member of the module, not a binding of it.
		for _, imported := range []*ast.Node{base, sharedmisc.ConstInitializer(base, typeChecker)} {
			if imported == nil {
				continue
			}
			binding := coresyntaxast.ImportedMember(imported, typeChecker)
			if binding != nil && binding.Module == "egg" && binding.Exported != nil && (*binding.Exported == "Controller" || *binding.Exported == "Service") {
				return sourceContainers().eggInstance
			}
		}
		symbol := typeChecker.GetSymbolAtLocation(base)
		if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
			symbol = typeChecker.GetAliasedSymbol(symbol)
		}
		if symbol == nil {
			return nil
		}
		class = symbol.ValueDeclaration
	}
	return nil
}
