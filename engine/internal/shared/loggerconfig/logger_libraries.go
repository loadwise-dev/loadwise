// Port of lib/shared/analysis/logger-libraries.ts.
// Calls on a logging library's logger, recognised by where the called method is declared rather
// than by what the receiver is named, so `this.pino.error(...)` and `appLog.info(...)` count too.
package loggerconfig

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const nodeModulesMarker = "/node_modules/"
const typesScope = "@types/"

// isLoggerPackage is membership in the TS `loggerPackages` set.
func isLoggerPackage(packageName string) bool {
	switch packageName {
	case "@nestjs/common", "bunyan", "consola", "log4js", "loglevel", "nestjs-pino", "pino", "signale", "winston":
		return true
	}
	return false
}

// @nestjs/common declares far more than its logger, so only methods of its logger classes count.
var nestLoggerOwner = jsre.MustCompile(`Logger(?:Service)?$`, "")

// Without type declarations, only module objects that are themselves ready loggers are known:
// `winston.info(...)`, `consola.warn(...)`, `log.error(...)` from loglevel, the static Nest `Logger`.
// This is the TS `readyLoggerExports.get(module)`; nil is `undefined`.
func readyLoggerExports(module string) []string {
	switch module {
	case "@nestjs/common":
		return []string{"Logger"}
	case "consola":
		return []string{"default", "*", "consola"}
	case "loglevel", "signale", "winston":
		return []string{"default", "*"}
	}
	return nil
}

// DeclaringPackage is the package whose node_modules directory holds the declaration, with an
// `@types/` scope mapped back to the package it describes.
func DeclaringPackage(declaration *ast.Node) (string, bool) {
	fileName := system.NormalizeSlashes(ast.GetSourceFileOfNode(declaration).FileName())
	start := strings.LastIndex(fileName, nodeModulesMarker)
	if start < 0 {
		return "", false
	}
	name := system.PackageNameOf(fileName[start+len(nodeModulesMarker):])
	// `@types/bunyan` describes `bunyan`.
	if strings.HasPrefix(name, typesScope) {
		return name[len(typesScope):], true
	}
	return name, true
}

// loggerPackageOf returns "" where the TS returns undefined: a logging package name is never empty.
func loggerPackageOf(declaration *ast.Node) string {
	packageName, ok := DeclaringPackage(declaration)
	if !ok || packageName == "" || !isLoggerPackage(packageName) {
		return ""
	}
	if packageName != "@nestjs/common" {
		return packageName
	}
	owner := tsx.Parent(declaration)
	isLoggerOwner := (ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner)) &&
		owner.Name() != nil &&
		nestLoggerOwner.Test(owner.Name().Text())
	if isLoggerOwner {
		return packageName
	}
	return ""
}

// LoggerLibraryOf is the logging package that declares the method `access` calls, when every
// declaration agrees.
func LoggerLibraryOf(access *ast.Node, checker *checker.Checker) (string, bool) {
	var declarations []*ast.Node
	if symbol := checker.GetSymbolAtLocation(access.Name()); symbol != nil {
		declarations = symbol.Declarations
	}
	if len(declarations) > 0 {
		// The TS `new Set(declarations.map(loggerPackageOf))`: undefined is one more distinct member.
		only := loggerPackageOf(declarations[0])
		for _, declaration := range declarations[1:] {
			if loggerPackageOf(declaration) != only {
				return "", false
			}
		}
		return only, only != ""
	}
	binding := coresyntaxast.ResolveImportedBinding(sharedmisc.UnwrapExpression(tsx.Unreparse(access.Expression())), checker, nil)
	if binding == nil || binding.Exported == nil {
		return "", false
	}
	for _, exported := range readyLoggerExports(binding.Module) {
		if exported == *binding.Exported {
			return binding.Module, true
		}
	}
	return "", false
}
