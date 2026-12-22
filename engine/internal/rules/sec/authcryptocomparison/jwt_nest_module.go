// Port of lib/security/auth-crypto/jwt-nest-module.ts.
//
// The NestJS JwtModule registration a provider's module makes: what it proves about expiry, pinned
// verify algorithms and public keys, for JwtService calls on an injected service.
package authcryptocomparison

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const nestJwt = "@nestjs/jwt"

// moduleJwtOptions holds what the JwtModule registration of a provider's module proves; each field is nil when
// unknown.
type moduleJwtOptions struct {
	// expiry is whether `signOptions.expiresIn` is set.
	expiry *bool
	// verifyAlgorithms is whether `verifyOptions.algorithms` is set.
	verifyAlgorithms *bool
	// publicKey is whether a `publicKey` is configured.
	publicKey *bool
}

var moduleOptionsCache = rule.NewKey[map[*ast.Symbol]*moduleJwtOptions]("authcryptocomparison.moduleOptionsCache")

type optionsArgumentResult struct {
	opaque  bool
	literal *ast.Node
}

func optionsArgument(call *ast.Node, optionsIndex int, context *model.SecurityRuleContext) optionsArgumentResult {
	argument := astkit.Argument(call, optionsIndex)
	if argument == nil || secexposure.IsFunctionExpressionLike(argument) {
		return optionsArgumentResult{}
	}
	resolved := secexposure.ResolveConstant(argument, context.Checker, 0)
	if !ast.IsObjectLiteralExpression(resolved) || secexposure.HasSpread(resolved) {
		return optionsArgumentResult{opaque: true}
	}
	return optionsArgumentResult{literal: resolved}
}

// propertyValue is the expression a property of an object literal holds; nil is undefined.
func propertyValue(object *ast.Node, name string, typeChecker *checker.Checker) *ast.Node {
	property := secexposure.FindProperty(object, name)
	if property == nil {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer())
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetShorthandAssignmentValueSymbol(property); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration != nil && ast.IsVariableDeclaration(declaration) && declaration.Parent.Flags&ast.NodeFlagsConst != 0 {
		return tsx.Unreparse(declaration.Initializer())
	}
	return property.Name()
}

func moduleArray(metadata *ast.Node, key string, typeChecker *checker.Checker) []*ast.Node {
	value := propertyValue(metadata, key, typeChecker)
	if value == nil {
		return nil
	}
	array := secexposure.ResolveConstant(value, typeChecker, 0)
	if ast.IsArrayLiteralExpression(array) {
		return array.Elements()
	}
	return nil
}

func isJwtModuleRegistration(expression *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsCallExpression(expression) || !ast.IsPropertyAccessExpression(calleeOf(expression)) {
		return false
	}
	access := calleeOf(expression)
	receiver, name := receiverOf(access), access.Name()
	if name.Text() != "register" && name.Text() != "registerAsync" {
		return false
	}
	namespace := ast.IsPropertyAccessExpression(receiver) && receiver.Name().Text() == "JwtModule"
	target := receiver
	exported := "JwtModule"
	if namespace {
		target = receiverOf(receiver)
		exported = "*"
	}
	return bindingIs(securitybindings.ImportedFrom(target, typeChecker), nestJwt, exported)
}

// A direct synchronous registration is the only one whose options can be read.
func registrationOptions(metadata *ast.Node, providers []*ast.Node, context *model.SecurityRuleContext) *ast.Node {
	imports := moduleArray(metadata, "imports", context.Checker)
	if slices.ContainsFunc(imports, ast.IsSpreadElement) || slices.ContainsFunc(providers, ast.IsSpreadElement) {
		return nil
	}
	for _, provider := range providers {
		token := provider
		if ast.IsObjectLiteralExpression(provider) {
			token = propertyValue(provider, "provide", context.Checker)
		}
		if bindingIs(securitybindings.ImportedFrom(token, context.Checker), nestJwt, "JwtService") {
			return nil
		}
	}
	registrations := []*ast.Node{}
	for _, expression := range imports {
		if isJwtModuleRegistration(expression, context.Checker) {
			registrations = append(registrations, expression)
		}
	}
	if len(registrations) != 1 || calleeOf(registrations[0]).Name().Text() != "register" {
		return nil
	}
	return optionsArgument(registrations[0], 0, context).literal
}

// nestedOptions is the nested `signOptions` or `verifyOptions` literal. `absent` is the TypeScript null: the registration
// leaves it out; a nil literal that is not absent is undefined.
func nestedOptions(options *ast.Node, key string, typeChecker *checker.Checker) (literal *ast.Node, absent bool) {
	nested := propertyValue(options, key, typeChecker)
	if nested == nil {
		return nil, true
	}
	resolved := secexposure.ResolveConstant(nested, typeChecker, 0)
	if ast.IsObjectLiteralExpression(resolved) && !secexposure.HasSpread(resolved) {
		return resolved, false
	}
	return nil, false
}

func boolPointer(value bool) *bool {
	return &value
}

func registrationExpiry(options *ast.Node, typeChecker *checker.Checker) *bool {
	signOptions, absent := nestedOptions(options, "signOptions", typeChecker)
	if signOptions == nil {
		if absent {
			return boolPointer(false)
		}
		return nil
	}
	expiry := propertyValue(signOptions, "expiresIn", typeChecker)
	if expiry == nil {
		return boolPointer(false)
	}
	value := secexposure.ResolveConstant(expiry, typeChecker, 0)
	if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) {
		return boolPointer(true)
	}
	return nil
}

func registrationVerifyAlgorithms(options *ast.Node, typeChecker *checker.Checker) *bool {
	verifyOptions, absent := nestedOptions(options, "verifyOptions", typeChecker)
	if verifyOptions == nil {
		if absent {
			return boolPointer(false)
		}
		return nil
	}
	if set, known := coresyntaxast.IsEffectivelySet(verifyOptions, "algorithms", typeChecker); known {
		return boolPointer(set)
	}
	return nil
}

func moduleJwtOptionsOf(metadata *ast.Node, providers []*ast.Node, context *model.SecurityRuleContext) *moduleJwtOptions {
	options := registrationOptions(metadata, providers, context)
	if options == nil {
		return &moduleJwtOptions{}
	}
	return &moduleJwtOptions{
		expiry:           registrationExpiry(options, context.Checker),
		verifyAlgorithms: registrationVerifyAlgorithms(options, context.Checker),
		publicKey:        boolPointer(propertyValue(options, "publicKey", context.Checker) != nil),
	}
}

// sameFlag is `previous === next` of two `boolean | undefined`.
func sameFlag(previous *bool, next *bool) bool {
	if previous == nil || next == nil {
		return previous == nil && next == nil
	}
	return *previous == *next
}

// agreedFlag is `previous === next ? next : undefined`.
func agreedFlag(previous *bool, next *bool) *bool {
	if sameFlag(previous, next) {
		return next
	}
	return nil
}

// A provider listed in modules that disagree keeps only what they agree on.
func agreedOptions(previous *moduleJwtOptions, next *moduleJwtOptions) *moduleJwtOptions {
	return &moduleJwtOptions{
		expiry:           agreedFlag(previous.expiry, next.expiry),
		verifyAlgorithms: agreedFlag(previous.verifyAlgorithms, next.verifyAlgorithms),
		publicKey:        agreedFlag(previous.publicKey, next.publicKey),
	}
}

func recordModuleOptions(expression *ast.Node, context *model.SecurityRuleContext, result map[*ast.Symbol]*moduleJwtOptions) {
	if !ast.IsCallExpression(expression) {
		return
	}
	if name, _ := secexposure.LibraryFunction(expression, context, []string{"@nestjs/common"}); name != "Module" {
		return
	}
	metadata := optionsArgument(expression, 0, context).literal
	if metadata == nil {
		return
	}
	providers := moduleArray(metadata, "providers", context.Checker)
	controllers := moduleArray(metadata, "controllers", context.Checker)
	options := moduleJwtOptionsOf(metadata, providers, context)
	for _, provider := range append(slices.Clone(providers), controllers...) {
		if !ast.IsIdentifier(provider) {
			continue
		}
		symbol := context.Checker.GetSymbolAtLocation(provider)
		if symbol == nil {
			continue
		}
		original := symbol
		if symbol.Flags&ast.SymbolFlagsAlias != 0 {
			original = context.Checker.GetAliasedSymbol(symbol)
		}
		if previous, known := result[original]; known {
			result[original] = agreedOptions(previous, options)
		} else {
			result[original] = options
		}
	}
}

func moduleOptionsByProvider(context *model.SecurityRuleContext) map[*ast.Symbol]*moduleJwtOptions {
	return moduleOptionsCache.InProgram(context.Program, func() map[*ast.Symbol]*moduleJwtOptions {
		result := map[*ast.Symbol]*moduleJwtOptions{}
		for _, sourceFile := range context.Program.TS.GetSourceFiles() {
			if sourceFile.IsDeclarationFile || !secexposure.FileMentions(sourceFile, []string{"@nestjs/common"}) {
				continue
			}
			for _, statement := range tsx.Statements(sourceFile.AsNode()) {
				if !ast.IsClassDeclaration(statement) {
					continue
				}
				for _, decorator := range statement.Decorators() {
					recordModuleOptions(tsx.Unreparse(decorator.Expression()), context, result)
				}
			}
		}
		return result
	})
}

// injectedModuleOptions is what the module of an injected JwtService proves; nil is undefined.
func injectedModuleOptions(call *ast.Node, context *model.SecurityRuleContext) *moduleJwtOptions {
	callee := ast.SkipOuterExpressions(calleeOf(call), ast.OEKAll)
	if context.Program == nil || !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := ast.SkipOuterExpressions(receiverOf(callee), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(receiver) || receiverOf(receiver).Kind != ast.KindThisKeyword {
		return nil
	}
	var declaration *ast.Node
	if symbol := context.Checker.GetSymbolAtLocation(receiver.Name()); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || !ast.IsConstructorDeclaration(tsx.Parent(declaration)) {
		return nil
	}
	if len(declaration.Decorators()) > 0 {
		return nil
	}
	owner := tsx.Parent(tsx.Parent(declaration))
	enclosingClass := tsx.FindAncestor(call, ast.IsClassLike)
	if owner.Name() == nil || owner != enclosingClass {
		return nil
	}
	ownerSymbol := context.Checker.GetSymbolAtLocation(owner.Name())
	if ownerSymbol == nil {
		return nil
	}
	return moduleOptionsByProvider(context)[ownerSymbol]
}
