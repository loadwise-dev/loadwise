package syncio

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type importBinding struct {
	moduleName   string
	kind         string // "namespace" or "named"
	importedName string
	statement    *ast.Node
}

type calleeDescription struct {
	receiver string
	binding  importBinding
	method   string
}

type neededImport struct {
	moduleName   string
	importedName string
}

type syncRewrite struct {
	callEdits   []sitefix.Edit
	imports     []neededImport
	anchor      *ast.Node
	swappedName string
	note        string
}

type rewriteCall func(call *ast.Node, sourceFile *ast.SourceFile) *syncRewrite

type importPlanResult struct {
	siteCount  int
	importEdit *sitefix.Edit
}

type mapCallback struct {
	callback *ast.Node
	mapCall  *ast.Node
}

const (
	syncSuffix            = "Sync"
	hashArgumentsWithSalt = 2
	concurrentMapMarker   = "await Promise.all("
	concurrencyReview     = "The calls in the map callback now run concurrently, so their order and error timing change."
)

var (
	fdSuffixRe = jsre.MustCompile(`fd$`, "i")

	fsMethods = jskit.NewSet(
		"accessSync", "appendFileSync", "chmodSync", "chownSync", "copyFileSync", "cpSync",
		"linkSync", "lstatSync", "lutimesSync", "mkdirSync", "mkdtempSync", "readdirSync",
		"readFileSync", "readlinkSync", "realpathSync", "renameSync", "rmdirSync", "rmSync",
		"statfsSync", "statSync", "symlinkSync", "truncateSync", "unlinkSync", "utimesSync",
		"writeFileSync",
	)
	fsMethodsWithoutOptions = jskit.NewSet("statSync", "lstatSync", "statfsSync")
	compressionMethods      = jskit.NewSet(
		"brotliCompressSync", "brotliDecompressSync", "deflateRawSync", "deflateSync",
		"gunzipSync", "gzipSync", "inflateRawSync", "inflateSync", "unzipSync",
		"zstdCompressSync", "zstdDecompressSync",
	)
	cryptoMethods = jskit.NewSet("argon2Sync", "generateKeyPairSync", "pbkdf2Sync", "scryptSync")
	bcryptMethods = map[string]string{
		"hashSync":    "hash",
		"compareSync": "compare",
		"genSaltSync": "genSalt",
	}
	bcryptModules       = jskit.NewSet("bcrypt", "bcryptjs")
	childProcessMethods = map[string]string{
		"execSync":     "exec",
		"execFileSync": "execFile",
	}
	portableProcessOptions = jskit.NewSet("cwd", "env", "timeout")
	perItemMethods         = jskit.NewSet(
		"map", "forEach", "flatMap", "filter", "reduce", "reduceRight",
		"some", "every", "find", "findIndex", "findLast", "findLastIndex",
	)
	rewriteKinds = []rewriteCall{fsRewrite, compressionRewrite, cryptoRewrite, childProcessRewrite}
)

func fixkitRequireReview(reason string, builder sitefix.Builder) sitefix.Builder {
	return fixkit.RequireReview(reason, builder, nil)
}

func isGeneratorFunction(fn *ast.Node) bool {
	switch {
	case ast.IsFunctionDeclaration(fn):
		return fn.AsFunctionDeclaration().AsteriskToken != nil
	case ast.IsFunctionExpression(fn):
		return fn.AsFunctionExpression().AsteriskToken != nil
	case ast.IsMethodDeclaration(fn):
		return fn.AsMethodDeclaration().AsteriskToken != nil
	}
	return false
}

func hasAsyncModifier(node *ast.Node) bool {
	for _, mod := range node.ModifierNodes() {
		if mod.Kind == ast.KindAsyncKeyword && !tsx.IsReparsed(mod) {
			return true
		}
	}
	return false
}

func bindingsOfImport(statement *ast.Node, localName string) *importBinding {
	imp := statement.AsImportDeclaration()
	moduleName := moduleNameOf(imp.ModuleSpecifier)
	if moduleName == "" || imp.ImportClause == nil {
		return nil
	}
	clause := imp.ImportClause.AsImportClause()
	if clause.IsTypeOnly() {
		return nil
	}
	if clause.Name() != nil && clause.Name().Text() == localName {
		return &importBinding{moduleName: moduleName, kind: "namespace", statement: statement}
	}
	namedBindings := clause.NamedBindings
	if namedBindings == nil {
		return nil
	}
	if ast.IsNamespaceImport(namedBindings) {
		if namedBindings.Name().Text() == localName {
			return &importBinding{moduleName: moduleName, kind: "namespace", statement: statement}
		}
		return nil
	}
	for _, element := range namedBindings.AsNamedImports().Elements.Nodes {
		spec := element.AsImportSpecifier()
		if spec.Name().Text() != localName || spec.IsTypeOnly {
			continue
		}
		importedName := spec.Name().Text()
		if spec.PropertyName != nil {
			importedName = spec.PropertyName.Text()
		}
		if importedName == "default" {
			return &importBinding{moduleName: moduleName, kind: "namespace", statement: statement}
		}
		return &importBinding{moduleName: moduleName, kind: "named", importedName: importedName, statement: statement}
	}
	return nil
}

func bindingsOfRequire(statement *ast.Node, localName string) *importBinding {
	declList := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
	if declList.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	for _, declaration := range declList.Declarations.Nodes {
		moduleName := requiredModuleName(declaration.Initializer())
		if moduleName == "" {
			continue
		}
		name := declaration.Name()
		if ast.IsIdentifier(name) && name.Text() == localName {
			return &importBinding{moduleName: moduleName, kind: "namespace", statement: statement}
		}
		if !ast.IsObjectBindingPattern(name) {
			continue
		}
		for _, element := range name.AsBindingPattern().Elements.Nodes {
			be := element.AsBindingElement()
			if be.DotDotDotToken != nil || be.Initializer != nil || !ast.IsIdentifier(be.Name()) {
				continue
			}
			if be.Name().Text() != localName {
				continue
			}
			key := be.PropertyName
			if key == nil {
				key = be.Name()
			}
			if ast.IsIdentifier(key) {
				return &importBinding{moduleName: moduleName, kind: "named", importedName: key.Text(), statement: statement}
			}
		}
	}
	return nil
}

func bindingOfStatement(statement *ast.Node, localName string) *importBinding {
	if ast.IsImportDeclaration(statement) {
		return bindingsOfImport(statement, localName)
	}
	if ast.IsVariableStatement(statement) {
		return bindingsOfRequire(statement, localName)
	}
	if ast.IsImportEqualsDeclaration(statement) {
		eq := statement.AsImportEqualsDeclaration()
		if !eq.IsTypeOnly && eq.Name().Text() == localName && eq.ModuleReference != nil && ast.IsExternalModuleReference(eq.ModuleReference) {
			moduleName := moduleNameOf(eq.ModuleReference.AsExternalModuleReference().Expression)
			if moduleName != "" {
				return &importBinding{moduleName: moduleName, kind: "namespace", statement: statement}
			}
		}
	}
	return nil
}

func resolveBinding(sourceFile *ast.SourceFile, localName string) *importBinding {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if binding := bindingOfStatement(statement, localName); binding != nil {
			return binding
		}
	}
	return nil
}

func describeCallee(call *ast.Node, sourceFile *ast.SourceFile) *calleeDescription {
	callee := call.Expression()
	if ast.IsIdentifier(callee) {
		binding := resolveBinding(sourceFile, callee.Text())
		if binding == nil || binding.kind != "named" {
			return nil
		}
		return &calleeDescription{binding: *binding, method: binding.importedName}
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.QuestionDotToken() != nil || !ast.IsIdentifier(callee.Expression()) {
		return nil
	}
	binding := resolveBinding(sourceFile, callee.Expression().Text())
	if binding == nil || binding.kind != "namespace" {
		return nil
	}
	return &calleeDescription{receiver: callee.Expression().Text(), binding: *binding, method: callee.Name().Text()}
}

func awaitable(call *ast.Node) bool {
	child := call
	for parent := tsx.Parent(call); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsPropertyDeclaration(parent) || ast.IsClassStaticBlockDeclaration(parent) || ast.IsDecorator(parent) {
			return false
		}
		if !ast.IsFunctionLike(parent) {
			continue
		}
		return hasAsyncModifier(parent) && parent.Body() == child
	}
	return false
}

func candidateCall(node *ast.Node) *ast.Node {
	call := fixkit.CalleeCall(node)
	if call != nil && awaitableCall(call) {
		return call
	}
	return nil
}

func awaitableCall(call *ast.Node) bool {
	if call.AsCallExpression().TypeArguments != nil || call.QuestionDotToken() != nil || !awaitable(call) {
		return false
	}
	parent := tsx.Parent(call)
	return parent == nil || !ast.IsAwaitExpression(parent)
}

func needsParentheses(call *ast.Node) bool {
	parent := tsx.Parent(call)
	if parent == nil {
		return false
	}
	if ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent) {
		return parent.Expression() == call
	}
	if ast.IsCallExpression(parent) || ast.IsNewExpression(parent) {
		return parent.Expression() == call
	}
	if ast.IsTaggedTemplateExpression(parent) {
		return parent.AsTaggedTemplateExpression().Tag == call
	}
	if ast.IsNonNullExpression(parent) {
		return true
	}
	if ast.IsBinaryExpression(parent) {
		bin := parent.AsBinaryExpression()
		return bin.OperatorToken.Kind == ast.KindAsteriskAsteriskToken && bin.Left == call
	}
	return false
}

func awaitedCallEdits(sourceFile *ast.SourceFile, call *ast.Node, newCalleeText string) []sitefix.Edit {
	callee := call.Expression()
	wrap := needsParentheses(call)
	prefix := "await "
	if wrap {
		prefix = "(await "
	}
	edits := []sitefix.Edit{{
		Start:   fixkit.Start(sourceFile, callee),
		End:     callee.End(),
		NewText: prefix + newCalleeText,
	}}
	if wrap {
		edits = append(edits, sitefix.Edit{Start: call.End(), End: call.End(), NewText: ")"})
	}
	return edits
}

func neededImports(sourceFile *ast.SourceFile, localName, moduleName, importedName string) ([]neededImport, bool) {
	if importedName == "" {
		importedName = localName
	}
	if binding := resolveBinding(sourceFile, localName); binding != nil {
		sameExport := binding.moduleName == moduleName && binding.kind == "named" && binding.importedName == importedName
		if sameExport {
			return nil, true
		}
		return nil, false
	}
	if fixkit.NameTaken(sourceFile, localName) {
		return nil, false
	}
	return []neededImport{{moduleName: moduleName, importedName: importedName}}, true
}

func makeResult(edits []sitefix.Edit, notes []string) *sitefix.Result {
	res := &sitefix.Result{Edits: edits}
	if len(notes) > 0 {
		res.Note = strings.Join(notes, " ")
	}
	return res
}

func fdLike(argument *ast.Node) bool {
	if argument == nil {
		return false
	}
	if ast.IsNumericLiteral(argument) {
		return true
	}
	return ast.IsIdentifier(argument) && fdSuffixRe.Test(argument.Text())
}

func hasSpreadArg(args []*ast.Node) bool {
	for _, arg := range args {
		if ast.IsSpreadElement(arg) {
			return true
		}
	}
	return false
}

func fsRewrite(call *ast.Node, sourceFile *ast.SourceFile) *syncRewrite {
	callee := describeCallee(call, sourceFile)
	if callee == nil || callee.binding.moduleName != "fs" || !fsMethods.Has(callee.method) {
		return nil
	}
	args := call.Arguments()
	var first *ast.Node
	if len(args) > 0 {
		first = args[0]
	}
	if fdLike(first) || hasSpreadArg(args) {
		return nil
	}
	if fsMethodsWithoutOptions.Has(callee.method) && len(args) > 1 {
		return nil
	}
	promiseName := callee.method[:len(callee.method)-len(syncSuffix)]
	if callee.receiver != "" {
		return &syncRewrite{callEdits: awaitedCallEdits(sourceFile, call, callee.receiver+".promises."+promiseName)}
	}
	imports, ok := neededImports(sourceFile, promiseName, "fs/promises", promiseName)
	if !ok || (len(imports) == 0 && fixkit.BindingConflict(call, promiseName, sourceFile.AsNode())) {
		return nil
	}
	return &syncRewrite{
		callEdits:   awaitedCallEdits(sourceFile, call, promiseName),
		imports:     imports,
		anchor:      callee.binding.statement,
		swappedName: promiseName,
	}
}

func fixWithImports(plans *importPlans, rewrite rewriteCall) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		if input.Node == nil || input.File == nil || input.File.Source == nil {
			return nil
		}
		sourceFile := input.File.Source
		call := candidateCall(input.Node)
		if call == nil {
			return nil
		}
		rw := rewrite(call, sourceFile)
		if rw == nil {
			return nil
		}
		var notes []string
		if rw.note != "" {
			notes = append(notes, rw.note)
		}
		plan := plans.of(sourceFile)
		if rw.swappedName != "" && plan.siteCount == 1 && ast.IsIdentifier(call.Expression()) {
			needsImport := len(rw.imports) > 0
			if swapped := swappedImportEdits(sourceFile, call.Expression(), rw.swappedName, needsImport); swapped != nil {
				edits := append(slices.Clone(rw.callEdits), swapped...)
				return makeResult(edits, notes)
			}
		}
		if len(rw.imports) == 0 || plan.importEdit == nil {
			return makeResult(rw.callEdits, notes)
		}
		edits := append(slices.Clone(rw.callEdits), *plan.importEdit)
		res := makeResult(edits, notes)
		if plan.siteCount > 1 {
			res.SeparateEdits = true
		}
		return res
	}
}

// importPlans keeps the import plan of each file for one run: every sync call of a file needs the same one, and building
// it visits the whole file for each call.
type importPlans struct {
	plans rule.Memo[*ast.SourceFile, *importPlanResult]
}

func (p *importPlans) of(sourceFile *ast.SourceFile) *importPlanResult {
	return p.plans.Get(sourceFile, func() *importPlanResult {
		plan := buildImportPlan(sourceFile)
		return &plan
	})
}

func buildImportPlan(sourceFile *ast.SourceFile) importPlanResult {
	var rewrites []*syncRewrite
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsCallExpression(node) && awaitableCall(node) {
			for _, rewrite := range rewriteKinds {
				if rw := rewrite(node, sourceFile); rw != nil {
					rewrites = append(rewrites, rw)
					break
				}
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	var importing []*syncRewrite
	for _, rw := range rewrites {
		if len(rw.imports) > 0 {
			importing = append(importing, rw)
		}
	}
	if len(importing) == 0 {
		return importPlanResult{siteCount: len(rewrites)}
	}
	var anchors []*ast.Node
	for _, rw := range importing {
		if rw.anchor != nil {
			anchors = append(anchors, rw.anchor)
		}
	}
	slices.SortStableFunc(anchors, func(left, right *ast.Node) int {
		return left.Pos() - right.Pos()
	})
	var anchor *ast.Node
	if len(anchors) > 0 {
		anchor = anchors[0]
	}
	namesByModule := &orderedModuleImports{}
	for _, rw := range importing {
		for _, imp := range rw.imports {
			namesByModule.add(imp.moduleName, imp.importedName)
		}
	}
	var importEdit *sitefix.Edit
	if anchor != nil {
		if edit, ok := importLinesEdit(sourceFile, anchor, namesByModule); ok {
			importEdit = &edit
		}
	}
	return importPlanResult{siteCount: len(rewrites), importEdit: importEdit}
}

func promisifiedRewrite(call *ast.Node, callee *calleeDescription, callbackName, moduleName string, sourceFile *ast.SourceFile) *syncRewrite {
	promisifyImports, ok := neededImports(sourceFile, "promisify", "util", "promisify")
	if !ok {
		return nil
	}
	anchor := callee.binding.statement
	if callee.receiver != "" {
		return &syncRewrite{
			callEdits: awaitedCallEdits(sourceFile, call, "promisify("+callee.receiver+"."+callbackName+")"),
			imports:   promisifyImports,
			anchor:    anchor,
		}
	}
	callbackImports, ok := neededImports(sourceFile, callbackName, moduleName, callbackName)
	if !ok {
		return nil
	}
	imports := make([]neededImport, 0, len(callbackImports)+len(promisifyImports))
	imports = append(imports, callbackImports...)
	imports = append(imports, promisifyImports...)
	return &syncRewrite{
		callEdits: awaitedCallEdits(sourceFile, call, "promisify("+callbackName+")"),
		imports:   imports,
		anchor:    anchor,
	}
}

func callbackFormRewrite(moduleName string, methods *jskit.Set[string]) rewriteCall {
	return func(call *ast.Node, sourceFile *ast.SourceFile) *syncRewrite {
		callee := describeCallee(call, sourceFile)
		if callee == nil || callee.binding.moduleName != moduleName || !methods.Has(callee.method) {
			return nil
		}
		if hasSpreadArg(call.Arguments()) {
			return nil
		}
		callbackName := callee.method[:len(callee.method)-len(syncSuffix)]
		return promisifiedRewrite(call, callee, callbackName, moduleName, sourceFile)
	}
}

var (
	compressionRewrite = callbackFormRewrite("zlib", compressionMethods)
	cryptoRewrite      = callbackFormRewrite("crypto", cryptoMethods)
)

func isPortableProcessOptions(argument *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(argument) {
		return false
	}
	for _, prop := range argument.AsObjectLiteralExpression().Properties.Nodes {
		if !ast.IsPropertyAssignment(prop) && !ast.IsShorthandPropertyAssignment(prop) {
			return false
		}
		name := prop.Name()
		if name == nil || !ast.IsIdentifier(name) || !portableProcessOptions.Has(name.Text()) {
			return false
		}
	}
	return true
}

func hasPortableProcessArguments(call *ast.Node, method string) bool {
	args := call.Arguments()
	if hasSpreadArg(args) || len(args) == 0 {
		return false
	}
	last := args[len(args)-1]
	if ast.IsObjectLiteralExpression(last) {
		return isPortableProcessOptions(last)
	}
	if method == "execSync" {
		return len(args) == 1
	}
	return len(args) == 1 || (len(args) == 2 && ast.IsArrayLiteralExpression(last))
}

func childProcessRewrite(call *ast.Node, sourceFile *ast.SourceFile) *syncRewrite {
	callee := describeCallee(call, sourceFile)
	if callee == nil || callee.binding.moduleName != "child_process" {
		return nil
	}
	callbackName, ok := childProcessMethods[callee.method]
	parent := tsx.Parent(call)
	if !ok || parent == nil || !ast.IsExpressionStatement(parent) {
		return nil
	}
	if !hasPortableProcessArguments(call, callee.method) {
		return nil
	}
	promisified := promisifiedRewrite(call, callee, callbackName, "child_process", sourceFile)
	if promisified == nil {
		return nil
	}
	promisified.note = "Output is no longer forwarded to the parent stderr."
	return promisified
}

func fixBcrypt(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	call := candidateCall(input.Node)
	if call == nil {
		call = mapCallbackCall(input.Node)
	}
	if call == nil {
		return nil
	}
	callee := describeCallee(call, sourceFile)
	if callee == nil {
		return nil
	}
	promiseName, ok := bcryptMethods[callee.method]
	if !ok || !bcryptModules.Has(callee.binding.moduleName) {
		return nil
	}
	args := call.Arguments()
	if hasSpreadArg(args) {
		return nil
	}
	if promiseName == "hash" && len(args) < hashArgumentsWithSalt {
		return nil
	}
	var mapEdits []sitefix.Edit
	if !awaitable(call) {
		var okMap bool
		mapEdits, okMap = asyncMapEdits(sourceFile, call)
		if !okMap {
			return nil
		}
	}
	var mapNote []string
	if len(mapEdits) > 0 {
		mapNote = []string{"The map callback becomes async under `Promise.all`, so the hashes run in parallel and keep their order."}
	}
	if callee.receiver != "" {
		edits := append(slices.Clone(mapEdits), awaitedCallEdits(sourceFile, call, callee.receiver+"."+promiseName)...)
		return makeResult(edits, mapNote)
	}
	imports, ok := neededImports(sourceFile, promiseName, callee.binding.moduleName, promiseName)
	if !ok {
		return nil
	}
	edits := append(slices.Clone(mapEdits), awaitedCallEdits(sourceFile, call, promiseName)...)
	if len(imports) > 0 {
		stmt := callee.binding.statement
		if ast.IsVariableStatement(stmt) &&
			(len(stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
				fixkit.Start(sourceFile, call) < stmt.End()) {
			return nil
		}
		importEdit, hasEdit := addedToBindingList(stmt, promiseName)
		if !hasEdit {
			names := &orderedModuleImports{}
			names.add(callee.binding.moduleName, promiseName)
			importEdit, hasEdit = importLinesEdit(sourceFile, stmt, names)
		}
		if !hasEdit {
			return nil
		}
		edits = append(edits, importEdit)
	}
	return makeResult(edits, mapNote)
}

func addedToBindingList(statement *ast.Node, name string) (sitefix.Edit, bool) {
	elements := bindingListOf(statement)
	if len(elements) == 0 {
		return sitefix.Edit{}, false
	}
	last := elements[len(elements)-1]
	if ast.IsBindingElement(last) && last.AsBindingElement().DotDotDotToken != nil {
		return sitefix.Edit{}, false
	}
	return sitefix.Edit{Start: last.End(), End: last.End(), NewText: ", " + name}, true
}

func bindingListOf(statement *ast.Node) []*ast.Node {
	if ast.IsImportDeclaration(statement) {
		clause := statement.AsImportDeclaration().ImportClause
		if clause == nil {
			return nil
		}
		bindings := clause.AsImportClause().NamedBindings
		if bindings != nil && ast.IsNamedImports(bindings) {
			return bindings.AsNamedImports().Elements.Nodes
		}
		return nil
	}
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	decls := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) == 0 {
		return nil
	}
	name := decls[0].Name()
	if name != nil && ast.IsObjectBindingPattern(name) {
		return name.AsBindingPattern().Elements.Nodes
	}
	return nil
}

func mapCallbackCall(node *ast.Node) *ast.Node {
	call := fixkit.CalleeCall(node)
	if call == nil || call.AsCallExpression().TypeArguments != nil || call.QuestionDotToken() != nil {
		return nil
	}
	if parent := tsx.Parent(call); parent != nil && ast.IsAwaitExpression(parent) {
		return nil
	}
	if mapCallbackOf(call) != nil {
		return call
	}
	return nil
}

func mapCallbackOf(call *ast.Node) *mapCallback {
	callback := tsx.Parent(call)
	for callback != nil && !ast.IsFunctionLike(callback) {
		if ast.IsPropertyDeclaration(callback) || ast.IsClassStaticBlockDeclaration(callback) || ast.IsDecorator(callback) {
			return nil
		}
		callback = tsx.Parent(callback)
	}
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return nil
	}
	if tsx.DeclaredType(callback) != nil {
		return nil
	}
	if call.Pos() < callback.Body().Pos() {
		return nil
	}
	if isGeneratorFunction(callback) || hasAsyncModifier(callback) {
		return nil
	}
	mapCall := tsx.Parent(callback)
	if mapCall == nil || !ast.IsCallExpression(mapCall) || len(mapCall.Arguments()) == 0 || mapCall.Arguments()[0] != callback || ast.IsOptionalChain(mapCall) {
		return nil
	}
	if !ast.IsPropertyAccessExpression(mapCall.Expression()) || mapCall.Expression().Name().Text() != "map" {
		return nil
	}
	if parent := tsx.Parent(mapCall); (parent != nil && ast.IsAwaitExpression(parent)) || !awaitable(mapCall) {
		return nil
	}
	return &mapCallback{callback: callback, mapCall: mapCall}
}

func hasEffectsAfter(callback *ast.Node, call *ast.Node) bool {
	found := false
	var visit func(current *ast.Node)
	visit = func(current *ast.Node) {
		if found || current == nil {
			return
		}
		if current.Pos() >= call.End() && hasEffect(current) {
			found = true
			return
		}
		tsx.ForEachChild(current, visit)
	}
	visit(callback.Body())
	return found
}

func hasEffect(node *ast.Node) bool {
	if ast.IsCallExpression(node) || ast.IsNewExpression(node) || ast.IsTaggedTemplateExpression(node) {
		return true
	}
	if ast.IsAwaitExpression(node) || ast.IsYieldExpression(node) || ast.IsDeleteExpression(node) {
		return true
	}
	if ast.IsPrefixUnaryExpression(node) {
		op := node.AsPrefixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(node) {
		op := node.AsPostfixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	if !ast.IsBinaryExpression(node) {
		return false
	}
	op := node.AsBinaryExpression().OperatorToken.Kind
	return op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment
}

func asyncMapEdits(sourceFile *ast.SourceFile, call *ast.Node) ([]sitefix.Edit, bool) {
	found := mapCallbackOf(call)
	if found == nil || hasEffectsAfter(found.callback, call) {
		return nil, false
	}
	wrap := needsParentheses(found.mapCall)
	mapStart := fixkit.Start(sourceFile, found.mapCall)
	callbackStart := fixkit.Start(sourceFile, found.callback)
	openText := "await Promise.all("
	closeText := ")"
	if wrap {
		openText = "(await Promise.all("
		closeText = "))"
	}
	return []sitefix.Edit{
		{Start: mapStart, End: mapStart, NewText: openText},
		{Start: callbackStart, End: callbackStart, NewText: "async "},
		{Start: found.mapCall.End(), End: found.mapCall.End(), NewText: closeText},
	}, true
}

func addsConcurrency(fix *sitefix.Result) bool {
	for _, edit := range fix.Edits {
		if strings.Contains(edit.NewText, concurrentMapMarker) {
			return true
		}
	}
	return false
}

func runsPerItem(node *ast.Node) bool {
	if node == nil {
		return false
	}
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if !ast.IsFunctionLike(current) || parent == nil || !ast.IsCallExpression(parent) {
			continue
		}
		if !slices.Contains(parent.Arguments(), current) || !ast.IsPropertyAccessExpression(parent.Expression()) {
			continue
		}
		if perItemMethods.Has(parent.Expression().Name().Text()) {
			return true
		}
	}
	return false
}

func reviewConcurrency(builder sitefix.Builder, reason string) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		fix := builder(input)
		if fix == nil {
			return nil
		}
		return fixkit.RequireReview(reason, func(sitefix.Input) *sitefix.Result { return fix }, func(*sitefix.Result) bool {
			return addsConcurrency(fix) || runsPerItem(input.Node)
		})(input)
	}
}
