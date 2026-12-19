// Port of lib/performance/analysis/schema-tooling.ts.
package perfanalysis

import (
	"path/filepath"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// ProgramUses maps a file key to the number of programs that use each export name of it.
type ProgramUses = *jskit.Map[string, *jskit.Map[string, int]]

// ProgramFileUses is one `[file, names]` entry of SchemaToolingTrackerState.AddUses.
type ProgramFileUses struct {
	File  string
	Names []NameCount
}

// NameCount is one `[name, count]` pair.
type NameCount struct {
	Name  string
	Count int
}

// SchemaToolingPlan is the `{ recordsFiles, enables }` object of the tracker's plan.
type SchemaToolingPlan struct {
	RecordsFiles bool
	Enables      bool
}

// SchemaToolingTrackerState is the object schemaToolingTracker returns.
type SchemaToolingTrackerState struct {
	programsForFile ProgramUses
	enabled         bool
	tracks          bool
	resolveKey      func(file string) string
}

// schemaToolingState is, per project: schema-mode flags of each package, each folder's project root, and the verdict
// per function.
type schemaToolingState struct {
	packageModes    map[string]*jskit.Set[string]
	rootByDirectory map[string]string
	entryUses       map[*ast.Node]bool
}

// schemaToolingProgram is the `fullProjects` WeakMap entry of a program: nil state when the program has none.
type schemaToolingProgram struct {
	state *schemaToolingState
}

var schemaFlag = jsre.MustCompile(`^GENERATE_(?:[A-Z0-9]+_)*SCHEMA$`, "")
var schemaModeInScript = jsre.MustCompile(`(?:^|\s)(GENERATE_(?:[A-Z0-9]+_)*SCHEMA)=(?:true|'true'|"true")(?=\s|$)`, "g")
var dynamicModuleAccess = jsre.MustCompile(`\b(?:require|import)\s*\(`, "")

// The native adapter's filter in getToolingSourceFiles is case-insensitive.
var nodeModulesFile = jsre.MustCompile(`[/\\]node_modules[/\\]`, "i")
var relativeSpecifier = jsre.MustCompile(`^[./]`, "")
var fullProjects = rule.NewKey[*schemaToolingProgram]("perfanalysis.fullProjects")

func programProjects(program *rule.Program) *schemaToolingProgram {
	return fullProjects.InProgram(program, func() *schemaToolingProgram { return &schemaToolingProgram{} })
}

// EnableSchemaTooling: a partial file list or one member of a project-reference graph cannot prove that all uses are
// tooling calls.
func EnableSchemaTooling(program *rule.Program) {
	programProjects(program).state = &schemaToolingState{
		packageModes:    map[string]*jskit.Set[string]{},
		rootByDirectory: map[string]string{},
		entryUses:       map[*ast.Node]bool{},
	}
}

func rootFor(fileSystem vfs.FS, source *ast.SourceFile, state *schemaToolingState) string {
	directory := dirname(system.NormalizeSlashes(source.FileName()))
	if known, ok := state.rootByDirectory[directory]; ok {
		return known
	}
	root := schema.FindProjectRoot(fileSystem, directory)
	state.rootByDirectory[directory] = root
	return root
}

// noteUnreadable is noteUnreadable of lib/shared/reporting/coverage-notes.ts: a path that is simply absent is
// expected; one that exists but cannot be read loses coverage. `cause` is the error's code, else its name. Node prints
// each distinct line once. TODO(F-scan-program): the TS says each (consequence, cause) pair once, whatever the location.
func noteUnreadable(program *rule.Program, code string, cause string, location string, consequence string) {
	if code == "ENOENT" || code == "ENOTDIR" {
		return
	}
	if code != "" {
		cause = code
	}
	program.Note("Note: could not read " + location + " (" + cause + "); " + consequence + ".")
}

func configuredModes(program *rule.Program, root string, state *schemaToolingState) *jskit.Set[string] {
	if known, ok := state.packageModes[root]; ok {
		return known
	}
	modes := jskit.NewSet[string]()
	manifestFile := root + "/package.json"
	unreadable := func(code string, cause string) {
		// A package without a readable tooling declaration keeps normal advisories; only a missing file is expected.
		noteUnreadable(program, code, cause, filepath.Join(filepath.FromSlash(root), "package.json"), "kept normal advisories for that package")
	}
	parsed, err := system.ParseJsonFile(program.FS, manifestFile)
	if err != nil {
		// What ParseJsonFile fails with besides a read error is the SyntaxError of JSON.parse.
		unreadable(system.ErrorCode(err), "SyntaxError")
	} else if parsed == nil {
		// `null.private` throws.
		unreadable("", "TypeError")
	} else if manifest, ok := parsed.(map[string]any); ok {
		if manifest["private"] == true && manifest["exports"] == nil {
			// Object.values of the scripts: a map's values, or an array's elements.
			var scripts []any
			switch typed := manifest["scripts"].(type) {
			case map[string]any:
				for _, script := range typed {
					scripts = append(scripts, script)
				}
			case []any:
				scripts = typed
			}
			for _, script := range scripts {
				text, isString := script.(string)
				if !isString {
					continue
				}
				for _, match := range schemaModeInScript.All(text) {
					flag, _ := match.Group(1)
					modes.Add(flag)
				}
			}
		}
	}
	state.packageModes[root] = modes
	return modes
}

type schemaEnvMode struct {
	flag     string
	negative bool
}

func envMode(condition *ast.Node, typeChecker *checker.Checker) *schemaEnvMode {
	test := sharedmisc.UnwrapExpression(condition)
	negative := ast.IsPrefixUnaryExpression(test) && test.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	access := test
	if negative {
		access = sharedmisc.UnwrapExpression(test.AsPrefixUnaryExpression().Operand)
	}
	if !ast.IsPropertyAccessExpression(access) || access.QuestionDotToken() != nil || !schemaFlag.Test(access.Name().Text()) {
		return nil
	}
	env := access.Expression()
	if !ast.IsPropertyAccessExpression(env) || env.QuestionDotToken() != nil || env.Name().Text() != "env" ||
		!ast.IsIdentifier(env.Expression()) || env.Expression().Text() != "process" {
		return nil
	}
	if symbol := typeChecker.GetSymbolAtLocation(env.Expression()); symbol != nil {
		for _, declaration := range symbol.Declarations {
			if !ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
				return nil
			}
		}
	}
	return &schemaEnvMode{flag: access.Name().Text(), negative: negative}
}

func branchCallee(branch *ast.Node) *ast.Node {
	if ast.IsBlock(branch) {
		statements := branch.Statements()
		if len(statements) != 1 {
			return nil
		}
		branch = statements[0]
	}
	if !ast.IsExpressionStatement(branch) {
		return nil
	}
	call := sharedmisc.UnwrapExpression(branch.Expression())
	if ast.IsAwaitExpression(call) || ast.IsVoidExpression(call) {
		call = sharedmisc.UnwrapExpression(call.Expression())
	}
	if ast.IsCallExpression(call) && call.QuestionDotToken() == nil && ast.IsIdentifier(call.Expression()) {
		return call.Expression()
	}
	return nil
}

func resolveDeclaration(identifier *ast.Node, typeChecker *checker.Checker) *ast.Node {
	parent := identifier.Parent
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == identifier {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func isDynamicModuleCall(node *ast.Node) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(node.Expression())
	return callee.Kind == ast.KindImportKeyword || (ast.IsIdentifier(callee) && callee.Text() == "require")
}

func accessesModuleDynamically(source *ast.SourceFile) bool {
	if !dynamicModuleAccess.Test(source.Text()) {
		return false
	}
	var find func(node *ast.Node) bool
	find = func(node *ast.Node) bool {
		if isDynamicModuleCall(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, find)
	}
	return tsx.ForEachChildUntil(source.AsNode(), find)
}

// dynamicModuleTargets are the files a dynamic require/import() reaches; `*` when the specifier cannot be resolved
// statically. A bare package specifier (e.g. 'node:path') cannot reach a project file.
func dynamicModuleTargets(source *ast.SourceFile, typeChecker *checker.Checker) *jskit.Set[string] {
	targets := jskit.NewSet[string]()
	if !dynamicModuleAccess.Test(source.Text()) {
		return targets
	}
	var find func(node *ast.Node)
	find = func(node *ast.Node) {
		if isDynamicModuleCall(node) {
			var specifier *ast.Node
			if arguments := node.Arguments(); len(arguments) > 0 {
				specifier = arguments[0]
			}
			if specifier != nil && ast.IsStringLiteralLike(specifier) {
				target := sourceFileDeclaration(typeChecker.GetSymbolAtLocation(specifier))
				if target != nil {
					targets.Add(target.FileName())
				} else if relativeSpecifier.Test(specifier.Text()) {
					targets.Add(anyExport)
				}
			} else {
				targets.Add(anyExport)
			}
		}
		tsx.ForEachChild(node, find)
	}
	find(source.AsNode())
	return targets
}

// sourceFileDeclaration is `symbol?.declarations?.find(ts.isSourceFile)`.
func sourceFileDeclaration(symbol *ast.Symbol) *ast.SourceFile {
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if ast.IsSourceFile(declaration) {
			return declaration.AsSourceFile()
		}
	}
	return nil
}

func usesOnlyKnownCalls(owner *ast.Node, calls map[*ast.Node]bool, source *ast.SourceFile, typeChecker *checker.Checker) bool {
	ownerSource := ast.GetSourceFileOfNode(owner).AsNode()
	names := map[string]bool{owner.Name().Text(): true}
	bindings := map[*ast.Node]bool{owner.Name(): true}
	for call := range calls {
		bindings[call] = true
	}
	for _, statement := range source.Statements.Nodes {
		if !ast.IsImportDeclaration(statement) && !ast.IsExportDeclaration(statement) {
			continue
		}
		moduleSpecifier := statement.ModuleSpecifier()
		if moduleSpecifier == nil {
			continue
		}
		referencesOwner := false
		if symbol := typeChecker.GetSymbolAtLocation(moduleSpecifier); symbol != nil {
			for _, declaration := range symbol.Declarations {
				if declaration == ownerSource {
					referencesOwner = true
					break
				}
			}
		}
		if !referencesOwner {
			continue
		}
		if ast.IsExportDeclaration(statement) {
			return false
		}
		clause := statement.ImportClause()
		if clause == nil {
			continue
		}
		if defaultName := clause.Name(); defaultName != nil && resolveDeclaration(defaultName, typeChecker) == owner {
			return false
		}
		named := clause.AsImportClause().NamedBindings
		if named == nil {
			continue
		}
		if !ast.IsNamedImports(named) {
			return false
		}
		for _, specifier := range named.Elements() {
			if specifier.IsTypeOnly() || resolveDeclaration(specifier.Name(), typeChecker) != owner {
				continue
			}
			names[specifier.Name().Text()] = true
			bindings[specifier.Name()] = true
			if propertyName := specifier.PropertyName(); propertyName != nil {
				bindings[propertyName] = true
			}
		}
	}

	var escape func(node *ast.Node) bool
	escape = func(node *ast.Node) bool {
		if ast.IsImportEqualsDeclaration(node) && ast.IsExternalModuleReference(node.AsImportEqualsDeclaration().ModuleReference) {
			return true
		}
		if ast.IsIdentifier(node) && names[node.Text()] && !bindings[node] && resolveDeclaration(node, typeChecker) == owner {
			return true
		}
		return tsx.ForEachChildUntil(node, escape)
	}
	return !tsx.ForEachChildUntil(source.AsNode(), escape)
}

// toolingSourceFiles is `program.getToolingSourceFiles?.() ?? ...` filtered to the project's own non-declaration
// sources: the native adapter lists the source inputs outside node_modules.
func toolingSourceFiles(program *rule.Program) []*ast.SourceFile {
	files := []*ast.SourceFile{}
	for _, source := range program.TS.SourceFiles() {
		if !coresyntaxast.IsSourceInput(source.FileName()) || nodeModulesFile.Test(source.FileName()) {
			continue
		}
		if source.IsDeclarationFile {
			continue
		}
		files = append(files, source)
	}
	return files
}

type toolingUseInput struct {
	owner   *ast.Node
	root    string
	modes   *jskit.Set[string]
	program *rule.Program
	checker *checker.Checker
	state   *schemaToolingState
}

func findToolingUse(input toolingUseInput) bool {
	files := toolingSourceFiles(input.program)
	calls := map[*ast.Node]bool{}
	for _, source := range files {
		if !strings.Contains(source.Text(), "GENERATE_") || rootFor(input.program.FS, source, input.state) != input.root {
			continue
		}
		entryStatements := []*ast.Node{}
		for _, statement := range source.Statements.Nodes {
			if !ast.IsImportDeclaration(statement) && !ast.IsFunctionDeclaration(statement) &&
				!ast.IsTypeAliasDeclaration(statement) && !ast.IsInterfaceDeclaration(statement) {
				entryStatements = append(entryStatements, statement)
			}
		}
		if len(entryStatements) != 1 {
			continue
		}
		entry := entryStatements[0]
		if !ast.IsIfStatement(entry) || entry.AsIfStatement().ElseStatement == nil {
			continue
		}
		ifStatement := entry.AsIfStatement()
		mode := envMode(ifStatement.Expression, input.checker)
		if mode == nil || !input.modes.Has(mode.flag) {
			continue
		}
		toolingBranch, runtimeBranch := ifStatement.ThenStatement, ifStatement.ElseStatement
		if mode.negative {
			toolingBranch, runtimeBranch = ifStatement.ElseStatement, ifStatement.ThenStatement
		}
		tooling := branchCallee(toolingBranch)
		runtime := branchCallee(runtimeBranch)
		if tooling != nil && runtime != nil && resolveDeclaration(tooling, input.checker) == input.owner {
			calls[tooling] = true
		}
	}
	if len(calls) == 0 {
		return false
	}
	for _, source := range files {
		if accessesModuleDynamically(source) || !usesOnlyKnownCalls(input.owner, calls, source, input.checker) {
			return false
		}
	}
	return true
}

func isNamedFunction(node *ast.Node) bool {
	return ast.IsFunctionDeclaration(node) && node.Name() != nil
}

// RunsOnlyInSchemaTooling reports whether `owner` (a named function declaration) only runs in schema tooling.
func RunsOnlyInSchemaTooling(context *rule.Context, owner *ast.Node) bool {
	program := context.Program
	if program == nil {
		return false
	}
	state := programProjects(program).state
	if state == nil || !isNamedFunction(owner) || !ast.IsSourceFile(owner.Parent) {
		return false
	}
	if known, ok := state.entryUses[owner]; ok {
		return known
	}
	sourceFile := owner.Parent.AsSourceFile()
	root := rootFor(program.FS, sourceFile, state)
	modes := configuredModes(program, root, state)
	result := modes.Len() > 0 && findToolingUse(toolingUseInput{
		owner: owner, root: root, modes: modes, program: program, checker: context.Checker, state: state,
	})
	state.entryUses[owner] = result
	if result {
		toolingFunctionsByFile := schema.SchemaInventory(program).ToolingFunctions
		names, ok := toolingFunctionsByFile.Get(sourceFile.FileName())
		if !ok {
			names = jskit.NewSet[string]()
		}
		names.Add(owner.Name().Text())
		toolingFunctionsByFile.Set(sourceFile.FileName(), names)
	}
	return result
}

// SchemaToolingReason is the contextual reason of a finding in a function that only runs in schema tooling.
const SchemaToolingReason = "Only called from the project’s configured schema-generation branch; assess tooling time."

const anyExport = "*"

func importedNames(statement *ast.Node) []string {
	if ast.IsImportDeclaration(statement) {
		clause := statement.ImportClause()
		if clause != nil && clause.IsTypeOnly() {
			return []string{}
		}
		var named *ast.Node
		if clause != nil {
			named = clause.AsImportClause().NamedBindings
		}
		if (clause != nil && clause.Name() != nil) || (named != nil && !ast.IsNamedImports(named)) {
			return []string{anyExport}
		}
		if named == nil {
			return []string{}
		}
		return specifierNames(named.Elements())
	}
	if !ast.IsExportDeclaration(statement) || statement.IsTypeOnly() {
		return []string{}
	}
	exports := statement.AsExportDeclaration().ExportClause
	if exports == nil || !ast.IsNamedExports(exports) {
		return []string{anyExport}
	}
	return specifierNames(exports.Elements())
}

// specifierNames is `elements.filter((element) => !element.isTypeOnly).map((element) => (element.propertyName ??
// element.name).text)`.
func specifierNames(elements []*ast.Node) []string {
	names := []string{}
	for _, element := range elements {
		if !element.IsTypeOnly() {
			names = append(names, element.PropertyNameOrName().Text())
		}
	}
	return names
}

func isModuleReference(statement *ast.Node) bool {
	return (ast.IsImportDeclaration(statement) || ast.IsExportDeclaration(statement)) && statement.ModuleSpecifier() != nil
}

func namesUsedPerFile(
	files []*ast.SourceFile,
	typeChecker *checker.Checker,
	resolveKey func(file string) string,
) *jskit.Map[string, *jskit.Set[string]] {
	used := jskit.NewMap[string, *jskit.Set[string]]()
	addUse := func(file string, name string) {
		names, ok := used.Get(file)
		if !ok {
			names = jskit.NewSet[string]()
		}
		names.Add(name)
		used.Set(file, names)
	}
	addDynamicUses := func(source *ast.SourceFile) {
		for _, target := range dynamicModuleTargets(source, typeChecker).Values() {
			if target == anyExport {
				for _, other := range files {
					addUse(resolveKey(other.FileName()), anyExport)
				}
			} else {
				addUse(resolveKey(target), anyExport)
			}
		}
	}
	for _, source := range files {
		addDynamicUses(source)
	}
	for _, source := range files {
		for _, statement := range source.Statements.Nodes {
			if !isModuleReference(statement) {
				continue
			}
			target := sourceFileDeclaration(typeChecker.GetSymbolAtLocation(statement.ModuleSpecifier()))
			if target == nil {
				continue
			}
			for _, name := range importedNames(statement) {
				addUse(resolveKey(target.FileName()), name)
			}
		}
	}
	return used
}

// AnalyzesSchemaTooling: whether a scan can mark schema-tooling findings: only the performance analyzer reports them,
// so other checkers skip the per-program import inventory. `analyzers` is `readonly { pillar: string }[] |
// undefined`; the pillars are listed, a nil slice is `undefined` and an empty non-nil slice is `[]`.
func AnalyzesSchemaTooling(pillars []string) bool {
	return pillars == nil || containsString(pillars, "performance")
}

// SchemaToolingTracker is for programs created one by one while configs are visited: it records each program's
// imports and enables schema tooling while no project reference has been seen, then clears the reason from shared
// files.
func SchemaToolingTracker(tracks bool, resolveKey func(file string) string) *SchemaToolingTrackerState {
	return &SchemaToolingTrackerState{
		programsForFile: jskit.NewMap[string, *jskit.Map[string, int]](),
		tracks:          tracks,
		resolveKey:      resolveKey,
	}
}

// Plan is decided in scan order, so a program scanned on a worker thread is recorded as the serial scan would record
// it.
func (tracker *SchemaToolingTrackerState) Plan(usesReferences bool) SchemaToolingPlan {
	if !tracker.tracks {
		return SchemaToolingPlan{RecordsFiles: false, Enables: false}
	}
	// References never turn off again, so once they arrive with no program enabled, none will be.
	recordsFiles := !usesReferences || tracker.enabled
	if !usesReferences {
		tracker.enabled = true
	}
	return SchemaToolingPlan{RecordsFiles: recordsFiles, Enables: !usesReferences}
}

// Record is `record(program, usesReferences)`.
func (tracker *SchemaToolingTrackerState) Record(program *rule.Program, usesReferences bool) {
	plan := tracker.Plan(usesReferences)
	if plan.RecordsFiles {
		RecordProgramFiles(program, tracker.programsForFile, tracker.resolveKey)
	}
	if plan.Enables {
		EnableSchemaTooling(program)
	}
}

// AddUses adds the uses a worker thread recorded for one program.
func (tracker *SchemaToolingTrackerState) AddUses(uses []ProgramFileUses) {
	for _, use := range uses {
		counts, ok := tracker.programsForFile.Get(use.File)
		if !ok {
			counts = jskit.NewMap[string, int]()
		}
		for _, entry := range use.Names {
			previous, _ := counts.Get(entry.Name)
			counts.Set(entry.Name, previous+entry.Count)
		}
		tracker.programsForFile.Set(use.File, counts)
	}
}

// Clear is `clear(findings)`. `toolingFunctions` is `schemaInventory()?.toolingFunctions` of the scan: each program of
// the scan owns an inventory here, so the caller passes the tooling functions the programs recorded (nil without one).
func (tracker *SchemaToolingTrackerState) Clear(findings []*rule.Finding, toolingFunctions *jskit.Map[string, *jskit.Set[string]]) {
	clearMultiProgramSchemaToolingReason(findings, tracker.programsForFile, tracker.resolveKey, toolingFunctions)
}

// RecordProgramFiles records the exports each file of the program uses into programsForFile.
func RecordProgramFiles(program *rule.Program, programsForFile ProgramUses, resolveKey func(file string) string) {
	files := toolingSourceFiles(program)
	used := namesUsedPerFile(files, program.Checker, resolveKey)
	for _, file := range used.Keys() {
		names, _ := used.Get(file)
		counts, ok := programsForFile.Get(file)
		if !ok {
			counts = jskit.NewMap[string, int]()
		}
		recorded := names.Values()
		if names.Has(anyExport) {
			recorded = []string{anyExport}
		}
		for _, name := range recorded {
			previous, _ := counts.Get(name)
			counts.Set(name, previous+1)
		}
		programsForFile.Set(file, counts)
	}
}

// clearMultiProgramSchemaToolingReason: a file shared with another program is only a tooling-only use when no other
// program references the same generator; a program that reads other exports of the file does not call it.
func clearMultiProgramSchemaToolingReason(
	findings []*rule.Finding,
	programsForFile ProgramUses,
	resolveKey func(file string) string,
	toolingFunctionsByFile *jskit.Map[string, *jskit.Set[string]],
) {
	toolingFunctions := jskit.NewMap[string, *jskit.Set[string]]()
	if toolingFunctionsByFile != nil {
		for _, file := range toolingFunctionsByFile.Keys() {
			names, _ := toolingFunctionsByFile.Get(file)
			toolingFunctions.Set(resolveKey(file), names)
		}
	}
	for _, finding := range findings {
		if finding.String("contextualReason") != SchemaToolingReason || finding.File() == "" {
			continue
		}
		key := resolveKey(finding.File())
		counts, hasCounts := programsForFile.Get(key)
		wildcard := 0
		if hasCounts {
			wildcard, _ = counts.Get(anyExport)
		}
		shared := false
		names, hasTooling := toolingFunctions.Get(key)
		if hasTooling {
			for _, name := range names.Values() {
				count := 0
				if hasCounts {
					count, _ = counts.Get(name)
				}
				if count+wildcard > 1 {
					shared = true
					break
				}
			}
		}
		if shared || !hasTooling {
			finding.Delete("contextualReason")
		}
	}
}
