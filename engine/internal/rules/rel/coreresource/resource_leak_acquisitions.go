// Resources that must be given back on every path: file handles, TypeORM query runners, and browsers.
// Each rule only fires for a resource held in a local, so a
// resource that is returned, stored or passed on is never reported: its new owner decides when it ends.
package coreresource

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	sharedresource "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// acquisitionRule is the TS type `AcquisitionRule`.
type acquisitionRule string

const (
	ruleFileHandleNotClosed     acquisitionRule = "file-handle-not-closed"
	ruleQueryRunnerNotReleased  acquisitionRule = "query-runner-not-released"
	ruleBrowserNotClosed        acquisitionRule = "browser-not-closed"
	ruleDbPoolClientNotReleased acquisitionRule = "db-pool-client-not-released"
)

// ReferenceKindName is the TS type `ReferenceKind` (renamed: the function ReferenceKind owns that name in Go).
type ReferenceKindName string

const (
	ReferenceKindReleaseInFinally ReferenceKindName = "release-in-finally"
	ReferenceKindReleaseInCatch   ReferenceKindName = "release-in-catch"
	ReferenceKindReleaseElsewhere ReferenceKindName = "release-elsewhere"
	ReferenceKindUse              ReferenceKindName = "use"
	ReferenceKindHandoff          ReferenceKindName = "handoff"
)

// leakStateName is the TS type `LeakState`; "" is undefined.
type leakStateName string

const (
	stateConditionalFinallyRelease leakStateName = "conditional-finally-release"
	stateConditionalSuccessRelease leakStateName = "conditional-success-release"
	stateNeverReleased             leakStateName = "never-released"
	stateReleasedOnlyOnError       leakStateName = "released-only-on-error"
	stateReleasedOutsideFinally    leakStateName = "released-outside-finally"
	stateAwaitBeforeClose          leakStateName = "await-before-close"
)

var typeormPackage = jsre.MustCompile(`[\\/]node_modules[\\/]typeorm[\\/]`, "")

// A resource the code acquires and must give back, with the words the finding uses for it.
type acquisition struct {
	ruleID         acquisitionRule
	declaration    *ast.Node
	releaseMethods *jskit.Set[string]
	// Calls that give the resource to something that closes it later, such as a stream over a file.
	handoffMethods *jskit.Set[string]
	what           string
	consequence    string
	remedy         string
	// The advice when an early return or error can skip the release; pool checkouts use their own wording. "" is
	// undefined.
	bypassRemedy string
	// A use that keeps ownership here, such as a transaction passed in query options. Nil is undefined.
	borrows func(reference *ast.Node, container *ast.Node) bool
}

type moduleMember struct {
	moduleName string
	members    []string
}

// noMethods is read-only; resource_leak_sessions.go declares its own.
var noMethods = jskit.NewSet[string]()

type acquisitionMessageParts struct {
	what        string
	consequence string
	remedy      string
}

var fileHandleMessage = acquisitionMessageParts{
	what:        "a file handle",
	consequence: "its file descriptor stays open",
	remedy:      "Close it in a finally block, or declare it with `await using`.",
}
var queryRunnerMessage = acquisitionMessageParts{
	what:        "a TypeORM query runner",
	consequence: "its database connection is never returned to the pool",
	remedy:      "Release it in a finally block.",
}
var browserMessage = acquisitionMessageParts{
	what:        "a launched browser",
	consequence: "its browser process keeps running",
	remedy:      "Close it in a finally block.",
}

var pgPoolPackages = jsre.MustCompile(`[\\/]node_modules[\\/](?:@types[\\/])?(?:pg|pg-pool)[\\/]`, "")
var mysqlPromisePoolPackage = jsre.MustCompile(`[\\/]node_modules[\\/]mysql2[\\/]promise\.d\.[cm]?ts$`, "")
var pgPoolRelease = jskit.NewSet("release")
var mysqlPoolRelease = jskit.NewSet("release", "destroy")

// poolReleaseMethods returns nil where the TS returns undefined.
func poolReleaseMethods(call *ast.Node, typeChecker *checker.Checker) *jskit.Set[string] {
	method, _ := coresyntaxast.CalleeName(call, nil)
	if len(tsx.Arguments(call)) != 0 || (method != "connect" && method != "getConnection") {
		return nil
	}
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return nil
	}
	declaration := signature.Declaration()
	owner := tsx.Parent(declaration)
	if !ast.IsClassLike(owner) && !ast.IsInterfaceDeclaration(owner) {
		return nil
	}
	file := ast.GetSourceFileOfNode(declaration).FileName()
	ownerIsPool := owner.Name() != nil && owner.Name().Text() == "Pool"
	if method == "connect" && ownerIsPool && pgPoolPackages.Test(file) {
		return pgPoolRelease
	}
	if method == "getConnection" && ownerIsPool && mysqlPromisePoolPackage.Test(file) {
		return mysqlPoolRelease
	}
	return nil
}

func poolAcquisition(declaration *ast.Node, releaseMethods *jskit.Set[string]) *acquisition {
	return &acquisition{
		ruleID:         ruleDbPoolClientNotReleased,
		declaration:    declaration,
		releaseMethods: releaseMethods,
		handoffMethods: noMethods,
		what:           "a checked-out database connection",
		consequence:    "the checkout stays occupied and the pool can run out of connections",
		remedy:         "Call `release()` in a finally block, or transfer ownership to a caller that releases the connection.",
	}
}

var playwrightModules = map[string]bool{"playwright": true, "playwright-core": true}
var puppeteerModules = map[string]bool{"puppeteer": true, "puppeteer-core": true}
var playwrightEngines = map[string]bool{"chromium": true, "firefox": true, "webkit": true}
var playwrightLaunchers = map[string]bool{"launch": true, "launchPersistentContext": true}

// The JS pattern has only case-sensitive ASCII literals once [tT]ransaction is expanded.
func hasAcquisitionWords(text string) bool {
	for _, word := range []string{"open", "launch", "connect", "getConnection", "createQueryRunner", "transaction", "Transaction", "reserve", "startSession"} {
		if strings.Contains(text, word) {
			return true
		}
	}
	return false
}

func withoutNodePrefix(moduleName string) string {
	return strings.TrimPrefix(moduleName, "node:")
}

// requiredModule: the second result is false where the TS returns undefined.
func requiredModule(node *ast.Node, typeChecker *checker.Checker) (string, bool) {
	if node == nil || !ast.IsCallExpression(node) {
		return "", false
	}
	arguments := tsx.Arguments(node)
	callee := tsx.Unreparse(node.Expression())
	if len(arguments) != 1 || !coresyntaxast.IsUnshadowedGlobal(callee, "require", typeChecker) {
		return "", false
	}
	argument := tsx.Unreparse(arguments[0])
	if ast.IsStringLiteralLike(argument) {
		return argument.Text(), true
	}
	return "", false
}

// importSpecifierOrigin returns nil where the TS returns undefined.
func importSpecifierOrigin(declaration *ast.Node) *moduleMember {
	specifier := declaration.AsImportSpecifier()
	if specifier.IsTypeOnly {
		return nil
	}
	memberName := declaration.Name()
	if specifier.PropertyName != nil {
		memberName = specifier.PropertyName
	}
	member := memberName.Text()
	moduleSpecifier := declaration.Parent.Parent.Parent.AsImportDeclaration().ModuleSpecifier
	if !ast.IsStringLiteralLike(moduleSpecifier) {
		return nil
	}
	if member == "default" {
		return &moduleMember{moduleName: moduleSpecifier.Text(), members: []string{}}
	}
	return &moduleMember{moduleName: moduleSpecifier.Text(), members: []string{member}}
}

func importClauseOrigin(declaration *ast.Node) *moduleMember {
	importDeclaration := declaration.Parent.Parent
	if ast.IsImportClause(declaration) {
		importDeclaration = declaration.Parent
	}
	moduleSpecifier := importDeclaration.AsImportDeclaration().ModuleSpecifier
	if !ast.IsStringLiteralLike(moduleSpecifier) {
		return nil
	}
	return &moduleMember{moduleName: moduleSpecifier.Text(), members: []string{}}
}

func importEqualsOrigin(declaration *ast.Node) *moduleMember {
	moduleReference := declaration.AsImportEqualsDeclaration().ModuleReference
	if !ast.IsExternalModuleReference(moduleReference) {
		return nil
	}
	reference := moduleReference.AsExternalModuleReference().Expression
	if ast.IsStringLiteralLike(reference) {
		return &moduleMember{moduleName: reference.Text(), members: []string{}}
	}
	return nil
}

// initializerOf is `node.initializer` of a node that may or may not carry one; nil when it has none.
func initializerOf(node *ast.Node) *ast.Node {
	switch node.Kind {
	case ast.KindVariableDeclaration, ast.KindParameter, ast.KindBindingElement:
		return tsx.Unreparse(node.Initializer())
	}
	return nil
}

func requiredModuleOrigin(declaration *ast.Node, typeChecker *checker.Checker) *moduleMember {
	moduleName, ok := requiredModule(initializerOf(declaration), typeChecker)
	if !ok {
		return nil
	}
	return &moduleMember{moduleName: moduleName, members: []string{}}
}

func destructuredRequireOrigin(declaration *ast.Node, typeChecker *checker.Checker) *moduleMember {
	moduleName, ok := requiredModule(initializerOf(declaration.Parent.Parent), typeChecker)
	if !ok || !ast.IsObjectBindingPattern(declaration.Parent) {
		return nil
	}
	member := declaration.Name()
	if propertyName := declaration.AsBindingElement().PropertyName; propertyName != nil {
		member = propertyName
	}
	if ast.IsIdentifier(member) {
		return &moduleMember{moduleName: moduleName, members: []string{member.Text()}}
	}
	return nil
}

// Where a local name came from: the module and the member path below it. `import { promises as p }
// from 'fs'` gives `fs` and ['promises']; a default or namespace import gives an empty path. Nil where the TS returns
// undefined.
func importOrigin(declaration *ast.Node, typeChecker *checker.Checker) *moduleMember {
	if ast.IsImportSpecifier(declaration) {
		return importSpecifierOrigin(declaration)
	}
	if ast.IsImportClause(declaration) || ast.IsNamespaceImport(declaration) {
		return importClauseOrigin(declaration)
	}
	if ast.IsImportEqualsDeclaration(declaration) {
		return importEqualsOrigin(declaration)
	}
	if ast.IsVariableDeclaration(declaration) {
		return requiredModuleOrigin(declaration, typeChecker)
	}
	if ast.IsBindingElement(declaration) && ast.IsIdentifier(declaration.Name()) {
		return destructuredRequireOrigin(declaration, typeChecker)
	}
	return nil
}

// `fs.promises.open` resolves to `fs` + ['promises', 'open'] however the module was imported. Nil where the TS returns
// undefined.
func importedReference(expression *ast.Node, typeChecker *checker.Checker) *moduleMember {
	members := []string{}
	current := sharedmisc.UnwrapExpression(expression)
	for {
		member, ok := coresyntaxast.MemberAccess(current)
		if !ok {
			break
		}
		members = append(members, member.Name)
		current = sharedmisc.UnwrapExpression(member.Receiver)
	}
	if !ast.IsIdentifier(current) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(current)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if origin := importOrigin(declaration, typeChecker); origin != nil {
			slices.Reverse(members)
			if len(origin.members) != 0 {
				members = append(origin.members, members...)
			}
			origin.moduleName = withoutNodePrefix(origin.moduleName)
			origin.members = members
			return origin
		}
	}
	return nil
}

func sameMembers(actual []string, expected []string) bool {
	return slices.Equal(actual, expected)
}

func opensFileHandle(reference *moduleMember) bool {
	return (reference.moduleName == "fs/promises" && sameMembers(reference.members, []string{"open"})) ||
		(reference.moduleName == "fs" && sameMembers(reference.members, []string{"promises", "open"}))
}

// The close methods that end a launched browser, or nil when the call is no browser launch.
func browserReleaseMethods(reference *moduleMember) *jskit.Set[string] {
	moduleName, members := reference.moduleName, reference.members
	if playwrightModules[moduleName] && len(members) == 2 {
		engine, launcher := members[0], members[1]
		if playwrightEngines[engine] && playwrightLaunchers[launcher] {
			return jskit.NewSet("close")
		}
		return nil
	}
	if !puppeteerModules[moduleName] || len(members) != 1 {
		return nil
	}
	if members[0] == "launch" {
		return jskit.NewSet("close")
	}
	// A connected browser keeps running for its owner, so ending the connection is enough.
	if members[0] == "connect" {
		return jskit.NewSet("disconnect", "close")
	}
	return nil
}

func createsTypeormQueryRunner(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(call.Expression()))
	if name, _ := coresyntaxast.StaticMemberName(callee); name != "createQueryRunner" {
		return false
	}
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	return typeormPackage.Test(ast.GetSourceFileOfNode(signature.Declaration()).FileName())
}

// IsRuntimeImport excludes whole and inline type-only imports but retains side-effect imports.
func IsRuntimeImport(statement *ast.Node) bool {
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil {
		return true
	}
	if clause.AsImportClause().PhaseModifier == ast.KindTypeKeyword {
		return false
	}
	if clause.Name() != nil {
		return true
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings == nil {
		return false
	}
	if ast.IsNamespaceImport(bindings) {
		return true
	}
	// An empty `import {}` is kept at runtime under verbatimModuleSyntax.
	elements := bindings.Elements()
	return len(elements) == 0 || anyNode(elements, func(element *ast.Node) bool { return !element.AsImportSpecifier().IsTypeOnly })
}

func importsModule(sourceFile *ast.SourceFile, matches func(moduleName string) bool) bool {
	return anyNode(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		if !ast.IsImportDeclaration(statement) || !IsRuntimeImport(statement) {
			return false
		}
		moduleSpecifier := statement.AsImportDeclaration().ModuleSpecifier
		return ast.IsStringLiteralLike(moduleSpecifier) && matches(moduleSpecifier.Text())
	})
}

// acquisitionOf returns nil where the TS returns undefined.
func acquisitionOf(declaration *ast.Node, typeChecker *checker.Checker, isPlaywrightTestFile bool) *acquisition {
	if declaration.Initializer() == nil {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(tsx.Unreparse(declaration.Initializer()))
	if session := sessionCheckout(initializer, typeChecker); session != nil {
		return &acquisition{
			ruleID:         ruleDbPoolClientNotReleased,
			declaration:    declaration,
			handoffMethods: noMethods,
			releaseMethods: session.releaseMethods,
			what:           session.what,
			consequence:    session.consequence,
			remedy:         session.remedy,
			bypassRemedy:   session.bypassRemedy,
			borrows:        session.borrows,
		}
	}
	if ast.IsAwaitExpression(initializer) {
		call := sharedmisc.UnwrapExpression(tsx.Unreparse(initializer.Expression()))
		if !ast.IsCallExpression(call) {
			return nil
		}
		if releasesPoolCheckout := poolReleaseMethods(call, typeChecker); releasesPoolCheckout != nil {
			return poolAcquisition(declaration, releasesPoolCheckout)
		}
		reference := importedReference(tsx.Unreparse(call.Expression()), typeChecker)
		if reference == nil {
			return nil
		}
		if opensFileHandle(reference) {
			return &acquisition{
				ruleID:         ruleFileHandleNotClosed,
				declaration:    declaration,
				releaseMethods: jskit.NewSet("close"),
				handoffMethods: jskit.NewSet("createReadStream", "createWriteStream", "readableWebStream"),
				what:           fileHandleMessage.what,
				consequence:    fileHandleMessage.consequence,
				remedy:         fileHandleMessage.remedy,
			}
		}
		var releaseMethods *jskit.Set[string]
		if !isPlaywrightTestFile {
			releaseMethods = browserReleaseMethods(reference)
		}
		if releaseMethods != nil {
			return &acquisition{
				ruleID:         ruleBrowserNotClosed,
				declaration:    declaration,
				releaseMethods: releaseMethods,
				handoffMethods: noMethods,
				what:           browserMessage.what,
				consequence:    browserMessage.consequence,
				remedy:         browserMessage.remedy,
			}
		}
		return nil
	}
	if ast.IsCallExpression(initializer) && createsTypeormQueryRunner(initializer, typeChecker) {
		return &acquisition{
			ruleID:         ruleQueryRunnerNotReleased,
			declaration:    declaration,
			releaseMethods: jskit.NewSet("release"),
			handoffMethods: noMethods,
			what:           queryRunnerMessage.what,
			consequence:    queryRunnerMessage.consequence,
			remedy:         queryRunnerMessage.remedy,
		}
	}
	return nil
}

func IsUsingDeclaration(declaration *ast.Node) bool {
	flags := declaration.Parent.Flags
	return flags&ast.NodeFlagsUsing == ast.NodeFlagsUsing
}

// declaringStatement returns nil where the TS returns undefined.
func declaringStatement(declaration *ast.Node) *ast.Node {
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && len(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) == 1 {
		return statement
	}
	return nil
}

// Every use of the declared local, including from closures and methods written above it. A shorthand `{ browser }` names the local
// through its value symbol.
// ReferencesTo returns every Identifier use of the declared local.
func ReferencesTo(declaration *ast.Node, container *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	if !ast.IsIdentifier(declaration.Name()) {
		return []*ast.Node{}
	}
	name := declaration.Name().Text()
	references := []*ast.Node{}
	relmisc.WalkNodes(container, func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) || node.Text() != name || node == declaration.Name() {
			return false
		}
		var symbol *ast.Symbol
		if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
			symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
		} else {
			symbol = typeChecker.GetSymbolAtLocation(node)
		}
		if symbol != nil && symbol.ValueDeclaration == declaration {
			references = append(references, node)
		}
		return false
	}, nil)
	return references
}

// The reference with the wrappers that do not change what it is, such as `browser!` or `(browser)`.
func OutermostWrapper(node *ast.Node) *ast.Node {
	current := node
	for {
		parent := tsx.Parent(current)
		if !ast.IsParenthesizedExpression(parent) && !ast.IsNonNullExpression(parent) && !ast.IsAsExpression(parent) && !ast.IsSatisfiesExpression(parent) {
			return current
		}
		current = parent
	}
}

type releasePlacementKind string

const (
	placementFinally releasePlacementKind = "finally"
	placementCatch   releasePlacementKind = "catch"
	placementFunc    releasePlacementKind = "function"
	placementPlain   releasePlacementKind = "plain"
)

// A release counts when it sits in the finally block of a try inside the declaring block. One inside
// a nested function runs whenever that function does, so ownership has moved there.
func releasePlacement(release *ast.Node, container *ast.Node) releasePlacementKind {
	for child, parent := release, tsx.Parent(release); parent != nil && parent != container; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			return placementFunc
		}
		if ast.IsTryStatement(parent) && parent.AsTryStatement().FinallyBlock == child {
			return placementFinally
		}
		if ast.IsCatchClause(parent) {
			return placementCatch
		}
	}
	return placementPlain
}

var releaseKindByPlacement = map[releasePlacementKind]ReferenceKindName{
	placementFinally: ReferenceKindReleaseInFinally,
	placementCatch:   ReferenceKindReleaseInCatch,
	placementPlain:   ReferenceKindReleaseElsewhere,
}

// A stream kept in a local binding may be returned or passed on later, so its ownership stays manual.
func isBoundToVariable(call *ast.Node) bool {
	node := call
	for ast.IsParenthesizedExpression(tsx.Parent(node)) || ast.IsNonNullExpression(tsx.Parent(node)) {
		node = tsx.Parent(node)
	}
	parent := tsx.Parent(node)
	return ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == node
}

// autoCloseSettingKind is the TS type `AutoCloseSetting`.
type autoCloseSettingKind string

const (
	autoCloseOmitted autoCloseSettingKind = "omitted"
	autoCloseTrue    autoCloseSettingKind = "true"
	autoCloseFalse   autoCloseSettingKind = "false"
	autoCloseUnknown autoCloseSettingKind = "unknown"
)

func autoCloseOfValue(initializer *ast.Node) autoCloseSettingKind {
	switch sharedmisc.UnwrapExpression(tsx.Unreparse(initializer)).Kind {
	case ast.KindTrueKeyword:
		return autoCloseTrue
	case ast.KindFalseKeyword:
		return autoCloseFalse
	}
	return autoCloseUnknown
}

// What one object-literal member does to the running `autoClose` setting.
func autoCloseAfter(setting autoCloseSettingKind, prop *ast.Node) autoCloseSettingKind {
	if ast.IsSpreadAssignment(prop) {
		return autoCloseUnknown
	}
	if !ast.IsShorthandPropertyAssignment(prop) && !ast.IsPropertyAssignment(prop) {
		return setting
	}
	name, known := coresyntaxast.StaticPropertyName(prop.Name(), nil)
	if !known {
		return autoCloseUnknown
	}
	if name != "autoClose" {
		return setting
	}
	if ast.IsPropertyAssignment(prop) {
		return autoCloseOfValue(prop.Initializer())
	}
	return autoCloseUnknown
}

// A later spread or dynamic key can override a known autoClose setting.
func autoCloseSetting(call *ast.Node) autoCloseSettingKind {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return autoCloseOmitted
	}
	options := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	if !ast.IsObjectLiteralExpression(options) {
		return autoCloseUnknown
	}
	setting := autoCloseOmitted
	for _, property := range options.Properties() {
		setting = autoCloseAfter(setting, property)
	}
	return setting
}

var streamOpeningMethods = map[string]bool{"readableWebStream": true, "createReadStream": true, "createWriteStream": true}

// Awaiting a method reference does not invoke it. Only a discarded value rules
// out handing the method to another owner.
func uncalledMethodKind(parent *ast.Node) ReferenceKindName {
	if ast.IsAwaitExpression(parent) {
		parent = tsx.Parent(OutermostWrapper(parent))
	}
	if ast.IsExpressionStatement(parent) || ast.IsVoidExpression(parent) {
		return ReferenceKindUse
	}
	return ReferenceKindHandoff
}

// A stream opener hands ownership on unless the call keeps autoClose off (or, for readableWebStream, leaves it at its default).
func streamOpenerKind(method string, call *ast.Node, access *ast.Node) ReferenceKindName {
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
		return uncalledMethodKind(call)
	}
	autoClose := autoCloseSetting(call)
	if autoClose == autoCloseFalse {
		return ReferenceKindUse
	}
	if tsx.FindAncestor(call, ast.IsReturnStatement) != nil || isBoundToVariable(call) {
		return ReferenceKindHandoff
	}
	if method == "readableWebStream" && autoClose == autoCloseOmitted {
		return ReferenceKindUse
	}
	return ReferenceKindHandoff
}

func ReferenceKind(reference *ast.Node, container *ast.Node, releaseMethods *jskit.Set[string], handoffMethods *jskit.Set[string]) ReferenceKindName {
	if sharedresource.InsideNestedFunction(reference, container) {
		return ReferenceKindHandoff
	}
	node := OutermostWrapper(reference)
	access := tsx.Parent(node)
	if (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) || tsx.Unreparse(access.Expression()) != node {
		if sharedresource.InspectsOnly(node) {
			return ReferenceKindUse
		}
		return ReferenceKindHandoff
	}
	method, known := coresyntaxast.StaticMemberName(access)
	if !known {
		return ReferenceKindUse
	}
	if handoffMethods.Has(method) {
		if streamOpeningMethods[method] {
			access = OutermostWrapper(access)
			return streamOpenerKind(method, tsx.Parent(access), access)
		}
		return ReferenceKindHandoff
	}
	if !releaseMethods.Has(method) {
		return ReferenceKindUse
	}
	access = OutermostWrapper(access)
	call := tsx.Parent(access)
	if !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != access {
		return uncalledMethodKind(call)
	}
	placement := releasePlacement(call, container)
	if placement == placementFunc {
		return ReferenceKindHandoff
	}
	return releaseKindByPlacement[placement]
}

func finallyReleaseStatement(call *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	wrappedCall := OutermostWrapper(call)
	released := wrappedCall
	if ast.IsAwaitExpression(tsx.Parent(wrappedCall)) {
		released = tsx.Parent(wrappedCall)
	}
	expression := OutermostWrapper(released)
	statement := tsx.Parent(expression)
	if ast.IsExpressionStatement(statement) {
		return []*ast.Node{statement}
	}
	// Optional calls or evaluation of arguments can bypass the release before returning.
	if ast.IsReturnStatement(statement) && tsx.Unreparse(statement.Expression()) == expression && sharedresource.IsRequiredReleaseCall(call, typeChecker) {
		return []*ast.Node{statement}
	}
	return []*ast.Node{}
}

func releaseStatements(
	references []*ast.Node,
	kinds []ReferenceKindName,
	typeChecker *checker.Checker,
	placement ReferenceKindName,
) []*ast.Node {
	statements := []*ast.Node{}
	for index := range references {
		if kinds[index] != placement {
			continue
		}
		access := OutermostWrapper(tsx.Parent(OutermostWrapper(references[index])))
		call := transactionExecution(tsx.Parent(access))
		if call == nil {
			call = tsx.Parent(access)
		}
		if placement != ReferenceKindReleaseElsewhere {
			statements = append(statements, finallyReleaseStatement(call, typeChecker)...)
			continue
		}
		expression := call
		if ast.IsAwaitExpression(tsx.Parent(call)) {
			expression = tsx.Parent(call)
		}
		if ast.IsExpressionStatement(tsx.Parent(expression)) {
			statements = append(statements, tsx.Parent(expression))
		}
	}
	return statements
}

// The left operand of a discarded logical expression is tested without handing it to another owner.
func isStandaloneLogicalGuard(reference *ast.Node) bool {
	expression := OutermostWrapper(reference)
	operator := tsx.Parent(expression)
	if !ast.IsBinaryExpression(operator) || expression != tsx.Unreparse(operator.AsBinaryExpression().Left) {
		return false
	}
	kind := operator.AsBinaryExpression().OperatorToken.Kind
	return (kind == ast.KindAmpersandAmpersandToken ||
		kind == ast.KindBarBarToken ||
		kind == ast.KindQuestionQuestionToken) &&
		ast.IsExpressionStatement(tsx.Parent(OutermostWrapper(operator)))
}

func guardsDirectRelease(reference *ast.Node, release *ast.Node, typeChecker *checker.Checker) bool {
	if !isStandaloneLogicalGuard(reference) {
		return false
	}
	operator := tsx.Parent(OutermostWrapper(reference))
	if !ast.IsBinaryExpression(operator) || operator.AsBinaryExpression().OperatorToken.Kind != ast.KindAmpersandAmpersandToken {
		return false
	}
	right := sharedmisc.UnwrapExpression(tsx.Unreparse(operator.AsBinaryExpression().Right))
	call := right
	if ast.IsAwaitExpression(right) {
		call = sharedmisc.UnwrapExpression(tsx.Unreparse(right.Expression()))
	}
	return sharedresource.IsRequiredReleaseCall(call, typeChecker) &&
		ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) &&
		tsx.Unreparse(tsx.Unreparse(call.Expression()).Expression()) == OutermostWrapper(release)
}

// uniqueNodes is the insertion-ordered content of `new Set(nodes)`.
func uniqueNodes(nodes []*ast.Node) []*ast.Node {
	unique := []*ast.Node{}
	for _, node := range nodes {
		if !slices.Contains(unique, node) {
			unique = append(unique, node)
		}
	}
	return unique
}

func nodeSet(nodes []*ast.Node) map[*ast.Node]bool {
	set := map[*ast.Node]bool{}
	for _, node := range nodes {
		set[node] = true
	}
	return set
}

func releaseCanBeSkipped(
	statement *ast.Node,
	references []*ast.Node,
	kinds []ReferenceKindName,
	container *ast.Node,
	typeChecker *checker.Checker,
) bool {
	placement := ReferenceKindReleaseElsewhere
	if slices.Contains(kinds, ReferenceKindReleaseInFinally) {
		placement = ReferenceKindReleaseInFinally
	}
	releases := []*ast.Node{}
	for position, reference := range references {
		if kinds[position] == placement {
			releases = append(releases, reference)
		}
	}
	releaseCalls := uniqueNodes(releaseStatements(references, kinds, typeChecker, placement))
	catchReleaseCalls := uniqueNodes(releaseStatements(references, kinds, typeChecker, ReferenceKindReleaseInCatch))
	coverage := &sharedresource.ReleaseCoverage{
		AcquisitionEnd:    statement.End(),
		ReleaseCalls:      nodeSet(releaseCalls),
		CatchReleaseCalls: nodeSet(catchReleaseCalls),
		ReleasedBranches:  map[*ast.Node]bool{},
		References:        references,
		Checker:           typeChecker,
	}
	var alternateCleanups []*ast.Node
	if placement == ReferenceKindReleaseElsewhere {
		// `[...coverage.releaseCalls, ...coverage.catchReleaseCalls]` spreads two Sets, so a statement in both appears twice.
		alternateCleanups = append(slices.Clone(releaseCalls), catchReleaseCalls...)
	} else {
		alternateCleanups = releaseStatements(references, kinds, typeChecker, ReferenceKindReleaseElsewhere)
	}
	for _, release := range releases {
		protection := sharedresource.ProtectedReleaseScope(release, container, coverage)
		if protection != nil && !sharedresource.ExitsBeforeRelease(statement, protection, container, alternateCleanups) {
			return false
		}
	}
	return true
}

func awaitedHandleMethod(statement, reference *ast.Node) string {
	if !ast.IsExpressionStatement(statement) {
		return ""
	}
	awaited := tsx.Unreparse(statement.Expression())
	if !ast.IsAwaitExpression(awaited) {
		return ""
	}
	call := tsx.Unreparse(awaited.Expression())
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) {
		return ""
	}
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != reference {
		return ""
	}
	return access.Name().Text()
}

// Three consecutive statements in one block leave no handler between the I/O and close.
// Restrict the proof to a local constant used only by those two calls.
func awaitsBeforeClose(statement *ast.Node, references []*ast.Node) bool {
	block := tsx.Parent(statement)
	if len(references) != 2 || !ast.IsBlock(block) || statement.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	statements := tsx.Statements(block)
	index := slices.Index(statements, statement)
	if index < 0 || index+2 >= len(statements) || awaitedHandleMethod(statements[index+2], references[1]) != "close" {
		return false
	}
	switch awaitedHandleMethod(statements[index+1], references[0]) {
	case "read", "readFile", "write", "writeFile", "appendFile":
		return true
	}
	return false
}

// leakState: "" means the resource is released safely, or its ownership moved on.
func leakState(held *acquisition, typeChecker *checker.Checker) leakStateName {
	declaration, releaseMethods, handoffMethods := held.declaration, held.releaseMethods, held.handoffMethods
	statement := declaringStatement(declaration)
	if statement == nil || IsUsingDeclaration(declaration) {
		return ""
	}
	// A module-level resource is a singleton that lives as long as the process.
	databasePool := held.ruleID == ruleDbPoolClientNotReleased
	container := sharedresource.ResourceScope(statement)
	if ast.IsSourceFile(container) {
		return ""
	}
	references := ReferencesTo(declaration, container, typeChecker)
	kinds := make([]ReferenceKindName, len(references))
	for index, reference := range references {
		if (databasePool && isStandaloneLogicalGuard(reference)) || (held.borrows != nil && held.borrows(reference, container)) {
			kinds[index] = ReferenceKindUse
		} else {
			kinds[index] = ReferenceKind(reference, container, releaseMethods, handoffMethods)
		}
	}
	if slices.Contains(kinds, ReferenceKindHandoff) {
		return ""
	}
	if slices.Contains(kinds, ReferenceKindReleaseInFinally) {
		if releaseCanBeSkipped(statement, references, kinds, container, typeChecker) {
			return stateConditionalFinallyRelease
		}
		return ""
	}
	releasedInCatch := slices.Contains(kinds, ReferenceKindReleaseInCatch)
	if !slices.Contains(kinds, ReferenceKindReleaseElsewhere) {
		if releasedInCatch {
			return stateReleasedOnlyOnError
		}
		return stateNeverReleased
	}
	if releasedInCatch {
		if releaseCanBeSkipped(statement, references, kinds, container, typeChecker) {
			return stateConditionalSuccessRelease
		}
		return ""
	}
	if held.ruleID == ruleFileHandleNotClosed && awaitsBeforeClose(statement, references) {
		return stateAwaitBeforeClose
	}
	if releaseCanBeSkipped(statement, references, kinds, container, typeChecker) {
		return stateReleasedOutsideFinally
	}
	// Acquired and released with nothing done in between leaves no step that could fail.
	var lastRelease *ast.Node
	for position := len(kinds) - 1; position >= 0; position-- {
		if kinds[position] == ReferenceKindReleaseElsewhere {
			lastRelease = references[position]
			break
		}
	}
	for position, reference := range references {
		if kinds[position] == ReferenceKindUse &&
			(lastRelease == nil || reference.Pos() < lastRelease.Pos()) &&
			!(databasePool && lastRelease != nil && guardsDirectRelease(reference, lastRelease, typeChecker)) {
			return stateReleasedOutsideFinally
		}
	}
	return ""
}

func acquisitionMessage(held *acquisition, state leakStateName) string {
	declaration, what, consequence, remedy := held.declaration, held.what, held.consequence, held.remedy
	name := "resource"
	if ast.IsIdentifier(declaration.Name()) {
		name = declaration.Name().Text()
	}
	release := held.releaseMethods.Values()[0]
	if state == stateNeverReleased {
		return "`" + name + "` is " + what + " and `" + name + "." + release + "()` is never called, so " + consequence + ". " + remedy
	}
	if state == stateConditionalFinallyRelease && held.ruleID != ruleDbPoolClientNotReleased {
		return "A path can bypass the release of `" + name + "` in finally, so " + consequence + ". " + remedy
	}
	if state == stateConditionalSuccessRelease {
		return "A successful path can bypass `" + name + "." + release + "()`, so " + consequence + ". " + remedy
	}
	if state == stateReleasedOnlyOnError {
		return "`" + name + "` is " + what + " and `" + name + "." + release + "()` runs only when an error is caught, so the success path leaves it unreleased and " + consequence + ". " + remedy
	}
	if held.ruleID == ruleDbPoolClientNotReleased {
		bypassRemedy := held.bypassRemedy
		if bypassRemedy == "" {
			bypassRemedy = "Release the checkout on every path through a finally block."
		}
		return "A path can bypass `" + name + "." + release + "()`, so " + consequence + ". " + bypassRemedy
	}
	return "`" + name + "." + release + "()` is not in a finally block, so an error before it leaves " + what + " unreleased and " + consequence + ". " + remedy
}

// CheckAcquisitions is `checkAcquisitions`; the TS (sourceFile, file, checker, findings) arguments are context.File, rel.RelativeFile(context), context.Checker and context.Emit.
func CheckAcquisitions(context *rule.Context) {
	if !hasAcquisitionWords(context.Text) {
		return
	}
	isPlaywrightTestFile := importsModule(context.File, func(moduleName string) bool { return moduleName == "@playwright/test" })
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if !ast.IsVariableDeclaration(node) || !ast.IsIdentifier(node.Name()) {
			return false
		}
		held := acquisitionOf(node, context.Checker, isPlaywrightTestFile)
		if held == nil {
			return false
		}
		if state := leakState(held, context.Checker); state != "" {
			finding := sharedresource.FindingAt(context.File, rel.RelativeFile(context), node, string(held.ruleID), acquisitionMessage(held, state))
			if state == stateAwaitBeforeClose {
				finding.Set("confidence", "confirmed").Set("confidenceReason", evidence.SkippedFileClose)
			}
			context.Emit(finding)
		}
		return false
	}, nil)
}
