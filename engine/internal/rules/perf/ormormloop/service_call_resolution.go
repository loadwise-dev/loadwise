package ormormloop

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
)

// SignatureDeclaration returns nil where the TS returns undefined.
func SignatureDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if declaration, known := directCallDeclaration(call, typeChecker); known {
		return declaration
	}
	return resolveCallDeclaration(call, typeChecker)
}

func resolveCallDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if signature := typeChecker.GetResolvedSignature(call); signature != nil && signature.Declaration() != nil {
		return signature.Declaration()
	}
	return calleeSymbolDeclaration(call, typeChecker)
}

func calleeSymbolDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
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

// With one callable signature, argument checking and generic inference cannot select a different declaration.
// Look up the callee's type at this call site so aliases and flow narrowing still apply.
func directCallDeclaration(call *ast.Node, typeChecker *checker.Checker) (*ast.Node, bool) {
	return directCallTarget(call, typeChecker, false)
}

func directCallTarget(call *ast.Node, typeChecker *checker.Checker, projectOnly bool) (*ast.Node, bool) {
	if !ast.IsCallExpression(call) || len(call.Arguments()) == 0 {
		return nil, false
	}
	callee := call.Expression()
	if !ast.IsIdentifier(callee) && !ast.IsPropertyAccessExpression(callee) && !ast.IsElementAccessExpression(callee) {
		return nil, false
	}
	calleeType := typeChecker.GetTypeAtLocation(callee)
	// Both any and unresolved types carrying the any flag give declarationless
	// signatures after checking every argument. Inside with, the location API
	// can return an error type just because semantic queries are unavailable.
	if checker.IsTypeAny(calleeType) && callee.Flags&ast.NodeFlagsInWithStatement == 0 {
		return calleeSymbolDeclaration(call, typeChecker), true
	}
	if calleeType.Flags()&checker.TypeFlagsObject == 0 {
		return nil, false
	}
	signatures := typeChecker.GetCallSignatures(typeChecker.GetApparentType(calleeType))
	if len(signatures) == 1 {
		declaration := signatures[0].Declaration()
		return declaration, declaration != nil
	}
	if !projectOnly || len(signatures) == 0 || !ast.IsPropertyAccessExpression(callee) ||
		callee.Flags&ast.NodeFlagsInWithStatement != 0 || ast.IsOptionalChain(callee) || ast.IsOptionalChain(call) {
		return nil, false
	}
	// No overload choice can yield a project body if every candidate
	// and the unresolved-call fallback come from declarations.
	for _, signature := range signatures {
		if !inDeclarationFile(signature.Declaration()) {
			return nil, false
		}
	}
	if typeChecker.GetTypeAtLocation(callee.Expression()).Flags()&checker.TypeFlagsUnion != 0 {
		return nil, false
	}
	return nil, inDeclarationFile(calleeSymbolDeclaration(call, typeChecker))
}

func inDeclarationFile(declaration *ast.Node) bool {
	if declaration == nil {
		return false
	}
	file := ast.GetSourceFileOfNode(declaration)
	return file != nil && file.IsDeclarationFile
}

// IsProjectFunction is the type guard `declaration is FunctionWithBody`.
func IsProjectFunction(declaration *ast.Node) bool {
	if declaration == nil || !requestsources.IsFunctionLikeDeclaration(declaration) || declaration.Body() == nil {
		return false
	}
	file := ast.GetSourceFileOfNode(declaration)
	return !file.IsDeclarationFile && !strings.Contains(system.NormalizeSlashes(file.FileName()), "/node_modules/")
}

// canonicalUnionMethod is the first implementation by file and position among
// the class methods a union receiver can call, or nil when the call is not one.
// Checkers order union members by lookup history, so their own choice is not stable.
func canonicalUnionMethod(call, resolved *ast.Node, typeChecker *checker.Checker) *ast.Node {
	property := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(property) || !ast.IsIdentifier(property.Name()) {
		return nil
	}
	receiver := typeChecker.GetTypeAtLocation(property.Expression())
	if receiver == nil || receiver.Flags()&checker.TypeFlagsUnion == 0 {
		return nil
	}
	var chosen *ast.Node
	includesResolved := false
	for _, member := range receiver.Types() {
		symbol := typeChecker.GetPropertyOfType(member, property.Name().Text())
		if symbol == nil {
			return nil
		}
		implementation := classMethodImplementation(symbol)
		if implementation == nil {
			return nil
		}
		includesResolved = includesResolved || containsNode(symbol.Declarations, resolved)
		if chosen == nil || precedes(implementation, chosen) {
			chosen = implementation
		}
	}
	if !includesResolved {
		return nil
	}
	return chosen
}

// classMethodImplementation is the one project implementation of a method
// declared, with any overloads, in a single class.
func classMethodImplementation(symbol *ast.Symbol) *ast.Node {
	var implementation, owner *ast.Node
	for _, declaration := range symbol.Declarations {
		if !ast.IsMethodDeclaration(declaration) || (owner != nil && tsx.Parent(declaration) != owner) {
			return nil
		}
		owner = tsx.Parent(declaration)
		switch {
		case IsProjectFunction(declaration) && implementation == nil:
			implementation = declaration
		case declaration.Body() != nil:
			return nil
		}
	}
	if owner == nil || !ast.IsClassDeclaration(owner) {
		return nil
	}
	return implementation
}

// precedes orders declarations by file name, in UTF-16 order as in JS, then by position.
func precedes(declaration, other *ast.Node) bool {
	if order := jskit.CompareStrings(ast.GetSourceFileOfNode(declaration).FileName(), ast.GetSourceFileOfNode(other).FileName()); order != 0 {
		return order < 0
	}
	return declaration.Pos() < other.Pos()
}

func ServiceSignatureDeclaration(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	return serviceImplementation(call, SignatureDeclaration(call, typeChecker), typeChecker)
}

// ProjectServiceFunction is for loop roots only. Nested calls need the
// precise external declaration to identify a database driver.
func ProjectServiceFunction(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	declaration, known := directCallTarget(call, typeChecker, true)
	if !known {
		declaration = resolveCallDeclaration(call, typeChecker)
	}
	target := serviceImplementation(call, declaration, typeChecker)
	if !IsProjectFunction(target) {
		return nil
	}
	return target
}

func serviceImplementation(call, declaration *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if declaration == nil || (!ast.IsFunctionDeclaration(declaration) && !ast.IsMethodDeclaration(declaration)) {
		return declaration
	}
	if ast.IsMethodDeclaration(declaration) && ast.IsCallExpression(call) {
		if method := canonicalUnionMethod(call, declaration, typeChecker); method != nil {
			return method
		}
	}
	if declaration.Body() != nil {
		return declaration
	}
	if declaration.Name() == nil || ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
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

var whitespaceRuns = jsre.MustCompile(`\s+`, "g")

const maxCalleeLabelLength = 60

func CalleeLabel(call *ast.Node) string {
	text := whitespaceRuns.Replace(scanner.GetTextOfNode(call.Expression()), func(match *jsre.Match) string { return "" })
	if jskit.Length(text) <= maxCalleeLabelLength {
		return text
	}
	if name, ok := stepName(call); ok {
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
