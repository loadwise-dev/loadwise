package evidencefrontendseo

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopstransaction"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type workKind string

const (
	ioWork     workKind = "io"
	cpuWork    workKind = "cpu"
	escapeWork workKind = "escape"
)

// Slow external or CPU work, or a write through a repository or manager that is not
// bound to the surrounding transaction.
type classifiedWork struct {
	label        string
	kind         workKind
	receiverKind string
}

// The work found, with the project functions the awaited call went through to reach it.
type foundWork struct {
	classifiedWork
	via []string
}

type workClassifier func(call *ast.Node, typeChecker *checker.Checker) *classifiedWork

// TransactionSpan is the `span` object of EnclosingTransaction: an unmanaged range, where it stays open, so an ended range is not a nesting parent later on.
type TransactionSpan struct {
	Start     int
	End       int
	Committed []TransactionRange
}

// TransactionRange is a `{ from, to }` committed range.
type TransactionRange struct {
	From int
	To   int
}

// EnclosingTransaction is the innermost transaction around a node, and the names its client and manager are reachable under (unexported in TS; exported here because the exported functions return it).
type EnclosingTransaction struct {
	Client        *string
	ClientBinding *ast.Symbol
	Manager       *string
	// Opener is the call that opened the transaction: the callback's `transaction(...)` or the span's start.
	Opener *ast.Node
	// Callback is the callback the transaction runs, when it was opened with one.
	Callback *ast.Node
	// BeforeHandlerRollback: the node sits in a catch or finally block that rolls back the transaction after it.
	BeforeHandlerRollback bool
	// Span is nil for a managed transaction.
	Span *TransactionSpan
}

// A project method that calls a project method that does the IO is the realistic service ->
// provider shape.
const projectResolutionDepth = 2

func calledName(callee *ast.Node) *ast.Node {
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name()
	}
	if ast.IsIdentifier(callee) {
		return callee
	}
	return nil
}

func isGlobalFetch(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsIdentifier(callee) {
		return coresyntaxast.IsUnshadowedGlobal(callee, "fetch", typeChecker)
	}
	member, ok := coresyntaxast.MemberAccess(callee)
	return ok && member.Name == "fetch" &&
		coresyntaxast.IsUnshadowedGlobal(ast.SkipOuterExpressions(member.Receiver, ast.OEKAll), "globalThis", typeChecker)
}

func isFsPromisesDeclaration(declaration *ast.Node) bool {
	if declaration == nil {
		return false
	}
	modulePath, _ := coresyntaxast.ModulePathOf(declaration)
	if !strings.HasPrefix(modulePath, "@types/node/") {
		return false
	}
	for parent := tsx.Parent(declaration); parent != nil; parent = tsx.Parent(parent) {
		if ast.IsModuleDeclaration(parent) {
			switch parent.Name().Text() {
			case "promises", "fs/promises", "node:fs/promises":
				return true
			}
		}
	}
	return false
}

// Limit SDK calls to known request methods. Some local SDK helpers also
// return promises, including Stripe's constructEventAsync.
func vendorRequest(call, declaration *ast.Node, method string, typeChecker *checker.Checker) string {
	var packages []string
	switch method {
	case "create":
		packages = []string{"stripe/", "openai/", "@anthropic-ai/sdk/", "twilio/"}
	case "send":
		packages = []string{"resend/", "@sendgrid/mail/"}
	case "generateContent":
		packages = []string{"@google/genai/"}
	default:
		if !ast.IsIdentifier(ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)) {
			return ""
		}
		packages = []string{"ofetch/"}
	}
	for _, name := range packages {
		if queryloopstransaction.IsInPackages(declaration, []string{name}) &&
			coresyntaxast.IsThenableType(typeChecker.GetTypeAtLocation(call), typeChecker) {
			if name == "ofetch/" {
				return "ofetch"
			}
			return strings.TrimSuffix(name, "/") + " " + method
		}
	}
	return ""
}

// Names the network or file IO a call performs, or returns an empty string for anything else.
func externalLabel(call *ast.Node, typeChecker *checker.Checker) string {
	if isGlobalFetch(call, typeChecker) {
		return "fetch"
	}
	callee := calledName(ast.SkipOuterExpressions(call.Expression(), ast.OEKAll))
	declaration := astkit.ResolvedDeclaration(call, typeChecker)
	if declaration == nil || callee == nil || callee.Text() == "" {
		return ""
	}
	if queryloopstransaction.IsInPackages(declaration, []string{"axios/"}) {
		return "axios"
	}
	for _, packageName := range []string{"got/", "ky/", "undici/", "node-fetch/", "@types/node-fetch/", "cross-fetch/", "superagent/", "@types/superagent/"} {
		if queryloopstransaction.IsInPackages(declaration, []string{packageName}) {
			return strings.Replace(strings.TrimPrefix(packageName, "@types/"), "/", "", 1)
		}
	}
	name := callee.Text()
	switch name {
	case "sendMail":
		if queryloopstransaction.IsInPackages(declaration, []string{"nodemailer/", "@types/nodemailer/"}) {
			return "nodemailer sendMail"
		}
	case "send":
		if queryloopstransaction.IsInPackages(declaration, []string{"@aws-sdk/", "@smithy/", "aws-sdk/"}) {
			return "AWS SDK send"
		}
	case "upload", "uploadToSignedUrl", "update", "download", "remove", "copy", "move":
		if queryloopstransaction.IsInPackages(declaration, []string{"@supabase/storage-js/"}) {
			return "Supabase storage " + name
		}
	case "writeFile", "appendFile", "copyFile", "rename", "unlink", "rm", "mkdir":
		if isFsPromisesDeclaration(declaration) {
			return "fs.promises." + name
		}
	}
	return vendorRequest(call, declaration, name, typeChecker)
}

// Password hashing deliberately burns tens to hundreds of milliseconds of CPU per call.
func passwordHashLabel(call *ast.Node, typeChecker *checker.Checker) string {
	callee := calledName(ast.SkipOuterExpressions(call.Expression(), ast.OEKAll))
	if callee == nil {
		return ""
	}
	name := callee.Text()
	if name != "hash" && name != "compare" && name != "verify" {
		return ""
	}
	declaration := astkit.ResolvedDeclaration(call, typeChecker)
	if declaration == nil || !queryloopstransaction.IsInPackages(declaration, []string{
		"bcrypt/", "@types/bcrypt/", "bcryptjs/", "@types/bcryptjs/", "argon2/", "@node-rs/bcrypt/", "@node-rs/argon2/",
	}) {
		return ""
	}
	modulePath, ok := coresyntaxast.ModulePathOf(declaration)
	if !ok {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(modulePath, "@types/"), "/")
	if strings.HasPrefix(parts[0], "@") {
		return parts[0] + "/" + parts[1] + " " + name
	}
	return parts[0] + " " + name
}

func slowWork(call *ast.Node, typeChecker *checker.Checker) *classifiedWork {
	if label := externalLabel(call, typeChecker); label != "" {
		return &classifiedWork{label: label, kind: ioWork}
	}
	if label := passwordHashLabel(call, typeChecker); label != "" {
		return &classifiedWork{label: label, kind: cpuWork}
	}
	return nil
}

// IsSharedReceiver recognizes this.repository, an imported repository or a module-level data source:
// never the transaction's own manager.
func IsSharedReceiver(expression *ast.Node, typeChecker *checker.Checker) bool {
	root := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for ast.IsPropertyAccessExpression(root) || ast.IsCallExpression(root) || ast.IsElementAccessExpression(root) {
		root = ast.SkipOuterExpressions(root.Expression(), ast.OEKAll)
	}
	if root.Kind == ast.KindThisKeyword {
		return true
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(root)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if ast.IsImportSpecifier(declaration) || ast.IsImportClause(declaration) || ast.IsNamespaceImport(declaration) {
		return true
	}
	return ast.IsVariableDeclaration(declaration) && ast.IsVariableDeclarationList(tsx.Parent(declaration)) &&
		ast.IsVariableStatement(tsx.Parent(tsx.Parent(declaration))) &&
		ast.IsSourceFile(tsx.Parent(tsx.Parent(tsx.Parent(declaration))))
}

// MySQL reads '#' to the end of the line and backslash escapes in strings while the other dialects
// read operators there, so an unknown dialect reports a write only when both readings agree.
func writesSql(sql string, dialect queryloopstransaction.TypeormDialect) bool {
	switch dialect {
	case queryloopstransaction.TypeormDialectMysql:
		return queryloopstransaction.IsWriteSql(sql, true)
	case queryloopstransaction.TypeormDialectOther:
		return queryloopstransaction.IsWriteSql(sql, false)
	}
	return queryloopstransaction.IsWriteSql(sql, false) && queryloopstransaction.IsWriteSql(sql, true)
}

// A TypeORM write through a repository or manager that is not bound to the surrounding transaction.
func escapedWrite(call *ast.Node, typeChecker *checker.Checker, dialect queryloopstransaction.TypeormDialect) *classifiedWork {
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || !IsSharedReceiver(callee.Expression(), typeChecker) {
		return nil
	}
	switch callee.Name().Text() {
	case "query":
		args := tsx.Arguments(call)
		if len(args) == 0 {
			return nil
		}
		sql, ok := queryloopstransaction.StaticSqlText(tsx.Unreparse(args[0]))
		if !ok || !writesSql(sql, dialect) {
			return nil
		}
	case "save", "insert", "update", "upsert", "delete", "remove", "softDelete", "softRemove", "restore", "recover", "increment", "decrement", "clear":
	default:
		return nil
	}
	declaration := astkit.ResolvedDeclaration(call, typeChecker)
	if declaration == nil || !queryloopstransaction.IsInPackages(declaration, []string{"typeorm/"}) {
		return nil
	}
	// A fix needs to know whether to bind a repository to the transaction or to swap a manager for
	// the transaction's.
	owner := tsx.Parent(declaration)
	receiverKind := ""
	if (ast.IsClassLike(owner) || ast.IsInterfaceDeclaration(owner)) && owner.Name() != nil {
		switch owner.Name().Text() {
		case "Repository":
			receiverKind = "repository"
		case "EntityManager":
			receiverKind = "manager"
		}
	}
	return &classifiedWork{label: tsx.Text(ast.GetSourceFileOfNode(callee), callee) + "()", kind: escapeWork, receiverKind: receiverKind}
}

func functionBodyOf(declaration *ast.Node) *ast.Node {
	if ast.IsVariableDeclaration(declaration) || ast.IsPropertyDeclaration(declaration) {
		initializer := declaration.Initializer()
		if initializer == nil {
			return nil
		}
		declaration = ast.SkipOuterExpressions(initializer, ast.OEKAll)
	}
	if requestsources.IsFunctionLikeDeclaration(declaration) {
		return tsx.Unreparse(declaration.Body())
	}
	return nil
}

func isProjectDeclaration(declaration *ast.Node) bool {
	if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return false
	}
	_, inModule := coresyntaxast.ModulePathOf(declaration)
	return !inModule
}

func nameOfDeclaration(declaration *ast.Node) string {
	if ast.IsFunctionDeclaration(declaration) || ast.IsMethodDeclaration(declaration) || ast.IsVariableDeclaration(declaration) || ast.IsPropertyDeclaration(declaration) {
		if name := declaration.Name(); name != nil && ast.IsIdentifier(name) {
			return name.Text()
		}
	}
	return "function"
}

// Finds work classify recognizes that a function body awaits (or returns) directly, descending
// through project calls up to depth hops.
func findWork(body *ast.Node, classify workClassifier, typeChecker *checker.Checker, depth int, visiting map[*ast.Node]bool) *foundWork {
	var found *foundWork
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found != nil || (node != body && ast.IsFunctionLike(node)) {
			return
		}
		if ast.IsCallExpression(node) && (queryloopstransaction.IsAwaited(node) || queryloopstransaction.IsReturned(node)) {
			found = workOf(node, classify, typeChecker, depth, visiting)
		}
		if found == nil {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(body)
	return found
}

func workOf(call *ast.Node, classify workClassifier, typeChecker *checker.Checker, depth int, visiting map[*ast.Node]bool) *foundWork {
	if work := classify(call, typeChecker); work != nil {
		return &foundWork{classifiedWork: *work, via: []string{}}
	}
	if depth == 0 {
		return nil
	}
	declaration := astkit.ResolvedDeclaration(call, typeChecker)
	if declaration == nil || !isProjectDeclaration(declaration) {
		return nil
	}
	body := functionBodyOf(declaration)
	if body == nil || visiting[declaration] {
		return nil
	}
	visiting[declaration] = true
	inner := findWork(body, classify, typeChecker, depth-1, visiting)
	delete(visiting, declaration)
	if inner != nil {
		inner.via = append([]string{nameOfDeclaration(declaration)}, inner.via...)
	}
	return inner
}

func typeFromPackages(valueType *checker.Type, packages []string) bool {
	for _, symbol := range []*ast.Symbol{valueType.Symbol(), valueType.Alias().Symbol()} {
		if symbol == nil {
			continue
		}
		for _, declaration := range symbol.Declarations {
			if queryloopstransaction.IsInPackages(declaration, packages) {
				return true
			}
		}
	}
	return false
}

func isTransactionCall(call *ast.Node, typeChecker *checker.Checker) bool {
	if queryloopstransaction.IsLibraryTransactionCall(call, typeChecker) {
		return true
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	// Callback-style transactions whose receiver type comes from the ORM or driver package.
	var packages []string
	switch callee.Name().Text() {
	case "$transaction":
		return true
	case "transaction":
		packages = []string{"typeorm/", "sequelize/", "sequelize-typescript/", "knex/", "drizzle-orm/"}
	case "withTransaction":
		packages = []string{"mongoose/", "mongodb/"}
	case "transactional":
		packages = []string{"@mikro-orm/"}
	default:
		return false
	}
	return typeFromPackages(typeChecker.GetTypeAtLocation(tsx.Unreparse(callee.Expression())), packages)
}

func hasBody(fn *ast.Node) bool {
	return fn.Body() != nil
}

func transactionIoEnclosingFunction(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(node), requestsources.IsFunctionLikeDeclaration)
}

func enclosingHandlers(node *ast.Node, owner *ast.Node) []*ast.Node {
	var handlers []*ast.Node
	for child, parent := node, tsx.Parent(node); parent != nil && parent != owner; child, parent = parent, tsx.Parent(parent) {
		if ast.IsCatchClause(parent) || (ast.IsTryStatement(parent) && parent.AsTryStatement().FinallyBlock == child) {
			handlers = append(handlers, child)
		}
	}
	return handlers
}

// A callback handed to a timer or microtask scheduler runs after the transaction callback has
// returned, so its work does not hold the transaction open.
func isDeferredCallback(callback *ast.Node, typeChecker *checker.Checker) bool {
	call := tsx.Parent(callback)
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) == 0 || tsx.Unreparse(args[0]) != callback {
		return false
	}
	deferringSchedulers := []string{"setImmediate", "setTimeout", "setInterval", "queueMicrotask"}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if ast.IsIdentifier(callee) {
		return slices.Contains(deferringSchedulers, callee.Text()) && queryloopstransaction.IsAmbient(callee, typeChecker)
	}
	if !ast.IsPropertyAccessExpression(callee) || !ast.IsIdentifier(tsx.Unreparse(callee.Expression())) {
		return false
	}
	owner := tsx.Unreparse(callee.Expression()).Text()
	scheduled := (owner == "process" && callee.Name().Text() == "nextTick") ||
		(owner == "globalThis" && slices.Contains(deferringSchedulers, callee.Name().Text()))
	return scheduled && queryloopstransaction.IsAmbient(callee.Name(), typeChecker)
}

func passesInline(call, callback *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		if ast.SkipOuterExpressions(argument, ast.OEKAll) == callback {
			return true
		}
	}
	return false
}

// The transaction calls a callback runs in: passed inline, or by the name of a local function.
func callbackOpeners(callback *ast.Node, typeChecker *checker.Checker) []*ast.Node {
	call := tsx.Parent(queryloopstransaction.OutermostWrapper(callback))
	if call != nil && ast.IsCallExpression(call) && passesInline(call, callback) {
		if isTransactionCall(call, typeChecker) {
			return []*ast.Node{call}
		}
		return nil
	}
	var openers []*ast.Node
	for _, candidate := range queryloopstransaction.CallsPassingFunction(callback, typeChecker) {
		if isTransactionCall(candidate, typeChecker) {
			openers = append(openers, candidate)
		}
	}
	return openers
}

// The call that invokes the name binding at node: work() for the reference in an awaited call.
func invocationOf(node, name *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(node) || node.Text() != name.Text() || typeChecker.GetSymbolAtLocation(node) != symbol {
		return nil
	}
	callee := node
	for tsx.Parent(callee) != nil && ast.IsOuterExpression(tsx.Parent(callee), ast.OEKAll) {
		callee = tsx.Parent(callee)
	}
	parent := tsx.Parent(callee)
	if parent != nil && ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == callee {
		return parent
	}
	return nil
}

// A function the transaction callback returns can still run inside it: the callback awaits a call to
// the same local helper. Work the helper awaits in that invocation is transaction work.
func invokedInTransaction(fn *ast.Node, typeChecker *checker.Checker) bool {
	name := queryloopstransaction.LocalBindingName(fn)
	if name == nil {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	scope := tsx.FindAncestor(tsx.Parent(queryloopstransaction.OutermostWrapper(fn)), ast.IsFunctionLike)
	if symbol == nil || scope == nil {
		return false
	}
	var visit func(*ast.Node) bool
	visit = func(child *ast.Node) bool {
		if child != scope && ast.IsFunctionLike(child) {
			return false
		}
		invocation := invocationOf(child, name, symbol, typeChecker)
		if invocation != nil && queryloopstransaction.IsAwaited(invocation) && calledInsideTransaction(invocation, typeChecker) {
			return true
		}
		return tsx.ForEachChildUntil(child, visit)
	}
	return visit(scope)
}

// The awaited invocation of a helper the callback also returns reports the same work the helper body
// holds; the project-call resolution reports it once, at that invocation.
func reportedThroughInvocation(node *ast.Node, typeChecker *checker.Checker) bool {
	fn := transactionIoEnclosingFunction(node)
	return fn != nil && queryloopstransaction.IsReturnedFunction(fn, typeChecker) && invokedInTransaction(fn, typeChecker)
}

func calledInsideTransaction(call *ast.Node, typeChecker *checker.Checker) bool {
	for parent := tsx.Parent(call); parent != nil; parent = tsx.Parent(parent) {
		if requestsources.IsFunctionLikeDeclaration(parent) && len(callbackOpeners(parent, typeChecker)) > 0 {
			return true
		}
	}
	return false
}

// Only the enclosing callback and candidate spans are shared by calls in a
// function. Span membership and handler boundaries depend on each call site.
type transactionScope struct {
	callback *ast.Node
	openers  []*ast.Node
	spans    []queryloopstransaction.TransactionSpan
}

var transactionScopes = rule.NewKey[map[*ast.Node]*transactionScope]("evidencefrontendseo.transactionScopes")

func findTransactionScope(owner *ast.Node, typeChecker *checker.Checker) *transactionScope {
	for parent := owner; parent != nil; parent = transactionIoEnclosingFunction(parent) {
		if isDeferredCallback(parent, typeChecker) {
			return nil
		}
		// A returned function's body runs after the callback, unless the callback also awaits it.
		if queryloopstransaction.IsReturnedFunction(parent, typeChecker) && !invokedInTransaction(parent, typeChecker) {
			return nil
		}
		openers := callbackOpeners(parent, typeChecker)
		if len(openers) == 0 {
			// A local function no reference outside its own body reaches does not inherit the transaction.
			if queryloopstransaction.IsUnusedLocalFunction(parent, typeChecker) {
				return nil
			}
			continue
		}
		return &transactionScope{callback: parent, openers: openers}
	}
	if !hasBody(owner) {
		return nil
	}
	spans := queryloopstransaction.TransactionSpans(owner, typeChecker)
	if len(spans) == 0 {
		return nil
	}
	return &transactionScope{spans: spans}
}

// EnclosingTransactions finds the innermost transaction around a node, with the name of its client:
// the callback parameter of a transaction(...) call, or a TypeORM QueryRunner between startTransaction()
// and commitTransaction().
func EnclosingTransactions(node *ast.Node, typeChecker *checker.Checker) []EnclosingTransaction {
	owner := transactionIoEnclosingFunction(node)
	if owner == nil {
		return nil
	}
	scopes := transactionScopes.InChecker(typeChecker, func() map[*ast.Node]*transactionScope {
		return make(map[*ast.Node]*transactionScope)
	})
	scope, known := scopes[owner]
	if !known {
		scope = findTransactionScope(owner, typeChecker)
		scopes[owner] = scope
	}
	if scope == nil {
		return nil
	}
	if parent := scope.callback; parent != nil {
		var client *string
		var binding *ast.Symbol
		if parameters := tsx.Parameters(parent); len(parameters) != 0 && ast.IsIdentifier(parameters[0].Name()) {
			identifier := parameters[0].Name()
			name := identifier.Text()
			client = &name
			binding = sharedmisc.SymbolOf(identifier, typeChecker)
		}
		transactions := make([]EnclosingTransaction, 0, len(scope.openers))
		for _, opener := range scope.openers {
			transactions = append(transactions, EnclosingTransaction{Client: client, ClientBinding: binding, Manager: client, Opener: opener, Callback: parent})
		}
		return transactions
	}
	// In a catch or finally block, the transaction is still open only until a rollback or commit there.
	handlers := enclosingHandlers(node, owner)
	position := tsx.Start(ast.GetSourceFileOfNode(node), node)
	for _, span := range scope.spans {
		if position < span.Start || node.End() > span.End {
			continue
		}
		if len(handlers) > 0 && !slices.ContainsFunc(handlers, func(handler *ast.Node) bool {
			return handler.Pos() <= span.End && span.End <= handler.End()
		}) {
			continue
		}
		if slices.ContainsFunc(span.Committed, func(committed queryloopstransaction.CommittedRange) bool {
			return committed.From <= position && node.End() <= committed.To
		}) {
			continue
		}
		committed := make([]TransactionRange, len(span.Committed))
		for index, interval := range span.Committed {
			committed[index] = TransactionRange(interval)
		}
		manager := span.Client + ".manager"
		return []EnclosingTransaction{{
			Client: &span.Client, ClientBinding: span.ClientBinding, Manager: &manager, Opener: span.Opener,
			BeforeHandlerRollback: len(handlers) > 0 && span.Rollback,
			Span:                  &TransactionSpan{Start: span.Start, End: span.End, Committed: committed},
		}}
	}
	return nil
}

// Mentions ignores property keys and computed element-access indices. Shorthand values count.
func Mentions(node *ast.Node, bindings map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(node) {
		binding := sharedmisc.SymbolOf(node, typeChecker)
		return binding != nil && bindings[binding]
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		isPropertyKey := (ast.IsPropertyAccessExpression(node) && child == node.Name()) ||
			(ast.IsElementAccessExpression(node) && child == tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression)) ||
			(ast.IsPropertyAssignment(node) && child == node.Name())
		return !isPropertyKey && Mentions(child, bindings, typeChecker)
	})
}

// A call handed the transaction client is DB work on that transaction, not an external call.
func describeTarget(work *foundWork, call *ast.Node) string {
	if len(work.via) == 0 {
		return "`" + work.label + "`"
	}
	written := tsx.Text(ast.GetSourceFileOfNode(call), ast.SkipOuterExpressions(call.Expression(), ast.OEKAll))
	via := make([]string, len(work.via))
	for index, name := range work.via {
		via[index] = "`" + name + "()`"
	}
	return "`" + written + "()`, which reaches `" + work.label + "` through " + strings.Join(via, " -> ") + ","
}

func message(work *foundWork, call *ast.Node, manager *string) string {
	target := describeTarget(work, call)
	if work.kind == escapeWork {
		handle := "the TypeORM transaction's manager"
		example := ""
		if manager != nil && *manager != "" {
			handle = "`" + *manager + "`"
			example = " (for example `" + *manager + ".getRepository(Entity)`)"
		}
		return "Awaiting " + target + " inside a database transaction writes through a TypeORM repository or manager that is not bound to the transaction, so the write autocommits on another pooled connection. It is not rolled back when the transaction fails, it can block on rows this transaction has locked, and each request holds two connections. Run it through " + handle + example + ", or pass " + handle + " to the helper that writes."
	}
	if work.kind == cpuWork {
		return "Awaiting " + target + " inside a database transaction callback keeps the transaction's pooled connection and its row or advisory locks held for the whole password hash, tens to hundreds of milliseconds of CPU. Concurrent writers queue on those locks and the pool drains under load. Compute the hash before opening the transaction and pass the result in."
	}
	return "Awaiting " + target + " inside a database transaction callback keeps the transaction's pooled connection and its row or advisory locks held until the external call returns. Slow upstreams exhaust the pool and serialize writers. Do the call before opening the transaction, or after commit (write an outbox row for side effects that must follow the data). Caveat: a side effect cannot roll back with the transaction, so a failure after it needs compensation."
}

// AwaitedTransactions finds the transaction a call runs in when the transaction waits for it,
// including calls joined into an aggregate that the transaction callback awaits or returns.
func AwaitedTransactions(node *ast.Node, typeChecker *checker.Checker) []EnclosingTransaction {
	var transactions []EnclosingTransaction
	resolved := false
	isReturnedFromTransaction := func(work *ast.Node) bool {
		transactions = EnclosingTransactions(node, typeChecker)
		resolved = true
		return slices.ContainsFunc(transactions, func(transaction EnclosingTransaction) bool {
			return transaction.Callback != nil && transaction.Callback == transactionIoEnclosingFunction(work)
		})
	}
	consumer := queryloopstransaction.AwaitedWorkConsumer(node, typeChecker, isReturnedFromTransaction, nil)
	if consumer == nil {
		return nil
	}
	if !resolved {
		transactions = EnclosingTransactions(node, typeChecker)
	}
	if len(transactions) == 0 || consumer == node {
		return transactions
	}
	var consumed []EnclosingTransaction
	for _, candidate := range EnclosingTransactions(consumer, typeChecker) {
		if slices.ContainsFunc(transactions, func(origin EnclosingTransaction) bool {
			return origin.Opener == candidate.Opener
		}) {
			consumed = append(consumed, candidate)
		}
	}
	return consumed
}

// The transaction's TypeORM manager, when the callback or the QueryRunner span really provides one.
// Another library passes its own transaction object (postgres.js hands the callback a
// TransactionSql), which has no getRepository or withRepository, so the manager fix cannot target it.
func typeormManager(transaction EnclosingTransaction, typeChecker *checker.Checker) *string {
	if transaction.Callback == nil {
		declaration := astkit.ResolvedDeclaration(transaction.Opener, typeChecker)
		if declaration != nil && queryloopstransaction.IsInPackages(declaration, []string{"typeorm/"}) {
			return transaction.Manager
		}
		return nil
	}
	parameters := tsx.Parameters(transaction.Callback)
	if len(parameters) == 0 || !ast.IsIdentifier(parameters[0].Name()) {
		return nil
	}
	if typeFromPackages(typeChecker.GetTypeAtLocation(parameters[0]), []string{"typeorm/"}) {
		name := parameters[0].Name().Text()
		return &name
	}
	return nil
}

func Check(node *ast.Node, context *rule.Context) {
	file := ast.GetSourceFileOfNode(node)
	if sharedmisc.TestPathKindInProjectOf(context, file.FileName(), func(fileName string) string {
		return requestnode.TestRelativePath(context.FS(), fileName)
	}) != sharedmisc.TestPathNone {
		return
	}
	transactions := AwaitedTransactions(node, context.Checker)
	// Checked only for calls a transaction waits for: it walks the scope around the enclosing function.
	if len(transactions) == 0 || reportedThroughInvocation(node, context.Checker) {
		return
	}
	dialect := queryloopstransaction.TypeormDriverDialect(context.Program.TS, context.Checker, file)
	reportNode := calledName(ast.SkipOuterExpressions(node.Expression(), ast.OEKAll))
	if reportNode == nil {
		reportNode = node
	}
	for _, transaction := range transactions {
		if transaction.ClientBinding != nil {
			bindings := map[*ast.Symbol]bool{transaction.ClientBinding: true}
			if slices.ContainsFunc(tsx.Arguments(node), func(argument *ast.Node) bool {
				return Mentions(tsx.Unreparse(argument), bindings, context.Checker)
			}) {
				continue
			}
		}
		work := workOf(node, slowWork, context.Checker, projectResolutionDepth, make(map[*ast.Node]bool))
		if work == nil && !transaction.BeforeHandlerRollback {
			work = workOf(node, func(call *ast.Node, typeChecker *checker.Checker) *classifiedWork {
				return escapedWrite(call, typeChecker, dialect)
			}, context.Checker, projectResolutionDepth, make(map[*ast.Node]bool))
		}
		if work == nil {
			continue
		}
		ruleID := "external-call-in-transaction"
		var manager *string
		var receiverDetails *rule.Object
		if work.kind == escapeWork {
			ruleID = "typeorm-transaction-client-escape"
			manager = typeormManager(transaction, context.Checker)
			if manager != nil && len(work.via) == 0 && work.receiverKind != "" {
				receiverDetails = rule.NewObject().Set("transactionReceiver", work.receiverKind).Set("transactionManager", *manager)
			}
		}
		context.Report(reportNode, ruleID, message(work, node, manager), "", receiverDetails)
		return
	}
}
