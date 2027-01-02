package perfanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// withinNodeModules is the path below the last `/node_modules/` of the file, and false when it is not under one.
func withinNodeModules(sourceFile *ast.SourceFile) (string, bool) {
	filename := system.NormalizeSlashes(sourceFile.FileName())
	start := strings.LastIndex(filename, nodeModulesMarker)
	if start < 0 {
		return "", false
	}
	return filename[start+len(nodeModulesMarker):], true
}

// TypeFromPackage is true when the type (every non-null member of a union) is declared by one of `packages` under
// node_modules, optionally with one of `typeNames` (nil when the TS argument is undefined).
func TypeFromPackage(typ *checker.Type, packages []string, typeNames []string) bool {
	if typ.Flags()&checker.TypeFlagsIntersection != 0 {
		for _, member := range typ.Types() {
			if TypeFromPackage(member, packages, typeNames) {
				return true
			}
		}
		return false
	}
	if typ.IsUnion() {
		const nullish = checker.TypeFlagsNull | checker.TypeFlagsUndefined
		hasNonNull := false
		for _, member := range typ.Types() {
			if member.Flags()&nullish != 0 {
				continue
			}
			hasNonNull = true
			if !TypeFromPackage(member, packages, typeNames) {
				return false
			}
		}
		return hasNonNull
	}
	symbol := typ.Symbol()
	if symbol == nil || (typeNames != nil && !containsString(typeNames, symbol.Name)) {
		return false
	}
	for _, declaration := range symbol.Declarations {
		withinModules, ok := withinNodeModules(ast.GetSourceFileOfNode(declaration))
		if !ok {
			continue
		}
		for _, name := range packages {
			if strings.HasPrefix(withinModules, name+"/") {
				return true
			}
		}
	}
	return false
}

// receiverFromModel is true when `access` (`receiver.method`) calls a project model of one of `packages`' ORM and the
// package's types are missing, so `typeFromPackage` cannot see it. Reduced precision: the model is recognised from
// source.
func receiverFromModel(fileSystem vfs.FS, access *ast.Node, typeChecker *checker.Checker, packages []string) bool {
	return modelFallbackInPackages(fileSystem, access, typeChecker, packages)
}

// CreatePackageTypeChecker: the returned function is `(node, packages, typeNames?) => boolean`.
func CreatePackageTypeChecker(fileSystem vfs.FS, typeChecker *checker.Checker) func(node *ast.Node, packages []string, typeNames []string) bool {
	nodeTypes := map[*ast.Node]*checker.Type{}
	// Client and builder probes can inspect the same unresolved receiver.
	// Cache its source identity, never the result of a package/name test.
	var lastFallback struct {
		node   *ast.Node
		client *importedClientResult
	}
	return func(node *ast.Node, packages []string, typeNames []string) bool {
		typ, known := nodeTypes[node]
		if !known {
			typ = typeChecker.GetTypeAtLocation(node)
			nodeTypes[node] = typ
		}
		if TypeFromPackage(typ, packages, typeNames) {
			return true
		}
		// An unresolved type: the driver's package may be missing, so recognise the client from source.
		if typ.Flags()&checker.TypeFlagsAny == 0 {
			return false
		}
		if lastFallback.node != node {
			lastFallback.client = importedClientForType(fileSystem, node, typeChecker, typ)
			lastFallback.node = node
		}
		client := lastFallback.client
		return client != nil && containsString(packages, client.PackageName) &&
			(typeNames == nil || containsString(typeNames, client.TypeName))
	}
}
