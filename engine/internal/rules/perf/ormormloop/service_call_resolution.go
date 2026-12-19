// Port of lib/performance/query-loops/service-call-resolution.ts.
package ormormloop

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/scanner"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontextunit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"

	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
)

// SignatureDeclaration returns nil where the TS returns undefined.
func SignatureDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if signature := typeChecker.GetResolvedSignature(call); signature != nil && signature.Declaration() != nil {
		return signature.Declaration()
	}
	name := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(name) {
		name = name.Name()
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// IsProjectFunction is the type guard `declaration is FunctionWithBody`.
func IsProjectFunction(declaration *ast.Node) bool {
	if declaration == nil || !requestsources.IsFunctionLikeDeclaration(declaration) || declaration.Body() == nil {
		return false
	}
	file := ast.GetSourceFileOfNode(declaration)
	return !file.IsDeclarationFile && !strings.Contains(system.NormalizeSlashes(file.FileName()), "/node_modules/")
}

func ServiceSignatureDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration := SignatureDeclaration(call, typeChecker)
	if declaration == nil || (!ast.IsFunctionDeclaration(declaration) && !ast.IsMethodDeclaration(declaration)) {
		return declaration
	}
	if declaration.Body() != nil || declaration.Name() == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return declaration
	}
	// The checker resolves the call to the chosen overload signature. Only use the
	// executable declaration of that same symbol, never a same-named implementation.
	symbol := typeChecker.GetSymbolAtLocation(declaration.Name())
	if symbol == nil || !containsNode(symbol.Declarations, declaration) {
		return declaration
	}
	var implementations []*ast.Node
	for _, sibling := range symbol.Declarations {
		if tsx.Parent(sibling) == tsx.Parent(declaration) && IsProjectFunction(sibling) {
			implementations = append(implementations, sibling)
		}
	}
	if len(implementations) == 1 {
		return implementations[0]
	}
	return declaration
}

// Only `receiver.name()`: unlike library-transactions' `methodName`, a bare `name()` call has none. ok is false where
// the TS returns undefined.
func accessedMethodName(call *ast.Node) (name string, ok bool) {
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

var whitespaceRuns = jsre.MustCompile(`\s+`, "g")

const maxCalleeLabelLength = 60

func CalleeLabel(call *ast.Node) string {
	text := whitespaceRuns.Replace(scanner.GetTextOfNode(call.Expression()), func(match *jsre.Match) string { return "" })
	if jskit.Length(text) <= maxCalleeLabelLength {
		return text
	}
	if name, ok := accessedMethodName(call); ok {
		return name
	}
	return text
}

func InsideCatch(node *ast.Node, owner *ast.Node) bool {
	for current := tsx.Parent(node); current != nil && current != owner; current = tsx.Parent(current) {
		if ast.IsCatchClause(current) {
			return true
		}
	}
	return false
}

// payloadAdapterOperations is the Set of the TS: the Payload Local API operations plus the database adapter ones.
var payloadAdapterOperations = jskit.NewSet(append(append([]string{}, reportcontextunit.PayloadOperations.Values()...),
	"findOne",
	"findDistinct",
	"findGlobalVersions",
	"createGlobal",
	"createVersion",
	"createGlobalVersion",
	"updateOne",
	"updateMany",
	"updateVersion",
	"updateGlobalVersion",
	"upsert",
	"deleteOne",
	"deleteMany",
	"deleteVersions",
	"countVersions",
	"countGlobalVersions",
	"queryDrafts",
	"copy",
)...)

// directoryOf is path.dirname of an absolute forward-slash path: a drive or filesystem root is its own parent.
func directoryOf(target string) string {
	lastSlash := -1
	for index := len(target) - 1; index >= 0; index-- {
		if target[index] == '/' {
			lastSlash = index
			break
		}
	}
	switch {
	case lastSlash < 0:
		return "."
	case lastSlash == 0:
		return "/"
	case lastSlash == 2 && target[1] == ':':
		return target[:3]
	}
	return target[:lastSlash]
}

// A manifest can change between scans even when a watch build keeps the same source file.
// Stop at the first boundary, including an unreadable or malformed package.
//
// The result is nil where the TS returns undefined. A nil fileSystem finds no manifest.
func sourceManifest(fileSystem vfs.FS, file *ast.SourceFile) map[string]any {
	if fileSystem == nil {
		return nil
	}
	current := directoryOf(file.FileName())
	for {
		manifestPath := current + "/package.json"
		if current == "/" || (len(current) == 3 && current[1] == ':') {
			manifestPath = current + "package.json"
		}
		if fileSystem.Stat(manifestPath) != nil {
			manifest := relcore.CreateManifestReader(fileSystem)(manifestPath)
			if system.IsRecord(manifest) {
				record, _ := manifest.(map[string]any)
				return record
			}
			return nil
		}
		parent := directoryOf(current)
		if parent == current {
			return nil
		}
		current = parent
	}
}

// isPayloadManifest is `manifest?.name === 'payload'`; a nil manifest is the TS undefined.
func isPayloadManifest(manifest map[string]any) bool {
	name, _ := manifest["name"].(string)
	return name == "payload"
}

// SourceManifest reads package.json files, hence the leading fileSystem; nil where the TS returns undefined.
func SourceManifest(fileSystem vfs.FS, file *ast.SourceFile) map[string]any {
	return sourceManifest(fileSystem, file)
}

// Installed Payload declarations already use the ORM rule. Here the signature points to the
// project implementation of the Local API in its source workspace.
func IsSourcePayloadFindByID(fileSystem vfs.FS, declaration *ast.Node) bool {
	member := declaration
	if ast.IsArrowFunction(declaration) {
		member = tsx.Parent(declaration)
	}
	if member == nil || (!ast.IsPropertyDeclaration(member) && !ast.IsMethodDeclaration(member)) {
		return false
	}
	if !ast.IsIdentifier(member.Name()) || member.Name().Text() != "findByID" {
		return false
	}
	owner := tsx.Parent(member)
	if owner == nil || !ast.IsClassDeclaration(owner) || owner.Name() == nil || owner.Name().Text() != "BasePayload" {
		return false
	}
	if _, packaged := perfanalysis.PackageOf(declaration); packaged {
		return false
	}
	return isPayloadManifest(sourceManifest(fileSystem, ast.GetSourceFileOfNode(declaration)))
}

// OperationFamily returns ok false where the TS returns undefined.
//
// TODO(F-scan-program): the TS reads package.json for the source-workspace Payload branches, which needs the leading
// fileSystem parameter the skeleton did not give this function; those two branches find no manifest here. Callers
// that can pass context.FS() use OperationFamilyWithFileSystem.
func OperationFamily(method string, declaration *ast.Node) (family string, ok bool) {
	return OperationFamilyWithFileSystem(nil, method, declaration)
}

// OperationFamilyWithFileSystem is operationFamily with the file system its package.json reads need.
func OperationFamilyWithFileSystem(fileSystem vfs.FS, method string, declaration *ast.Node) (family string, ok bool) {
	owningPackage, hasPackage := perfanalysis.PackageOf(declaration)
	if owningPackage == "@prisma/client" || owningPackage == ".prisma" || ormprisma.IsGeneratedPrismaFile(ast.GetSourceFileOfNode(declaration)) {
		if reportcontextunit.PrismaOperations.Has(method) {
			return "prisma", true
		}
		return "", false
	}
	typeName, hasTypeName := enclosingTypeName(declaration)
	if !hasPackage || owningPackage == "" {
		if hasTypeName && typeName == "BaseDatabaseAdapter" && payloadAdapterOperations.Has(method) &&
			isPayloadManifest(sourceManifest(fileSystem, ast.GetSourceFileOfNode(declaration))) {
			return "payload", true
		}
		return "", false
	}
	if owningPackage == "payload" && hasTypeName && typeName == "BaseDatabaseAdapter" && payloadAdapterOperations.Has(method) {
		return "payload", true
	}
	entry := FamilyEntry(owningPackage)
	if entry == nil {
		return "", false
	}
	if entry.Owners != nil && (!hasTypeName || !entry.Owners.Has(typeName)) {
		return "", false
	}
	// Redis clients expose each command in both lower and camel case.
	command := method
	if entry.Family == "redis" {
		command = jskit.ToLowerCase(method)
	}
	if entry.Operations.Has(command) {
		return entry.Family, true
	}
	return "", false
}

// Forks published under a scope, such as @n8n/typeorm, keep TypeORM's API. nil is undefined.
func FamilyEntry(owningPackage string) *reportcontextunit.PackageOperations {
	name := owningPackage
	if relcore.IsTypeormPackage(owningPackage) {
		name = "typeorm"
	}
	operations := reportcontextunit.ServiceLoopOperationsPackageOperations
	for index := range operations {
		for _, packageName := range operations[index].Packages {
			if packageName == name {
				return &operations[index]
			}
		}
	}
	return nil
}

// enclosingTypeName: ok is false where the TS returns undefined.
func enclosingTypeName(declaration *ast.Node) (name string, ok bool) {
	current := declaration
	for current != nil && !ast.IsClassLike(current) && !ast.IsInterfaceDeclaration(current) {
		current = tsx.Parent(current)
	}
	if current == nil || current.Name() == nil {
		return "", false
	}
	return current.Name().Text(), true
}

func containsNode(nodes []*ast.Node, target *ast.Node) bool {
	for _, node := range nodes {
		if node == target {
			return true
		}
	}
	return false
}
