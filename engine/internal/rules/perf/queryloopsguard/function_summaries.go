package queryloopsguard

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/queryloopsrequest"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A function reached from the root, with the project functions between them.
type frontierEntry struct {
	declaration model.FunctionWithBody
	via         []string
}

// What a function does by itself: its calls to databases, blocking calls, and the project functions it calls.
type ownFacts struct {
	queries  []model.QueryFact
	blocking []model.BlockingFact
	callees  []model.FunctionWithBody
}

// The parameter under judgement, and the consts of its function that parse it as a URL or resolve it as a path.
type subject struct {
	fn        model.FunctionWithBody
	parameter *ast.Node
	// name is the parameter's name; only parameters named by an identifier are judged.
	name   *ast.Node
	symbol *ast.Symbol
	urls   []*ast.Node
	paths  []*ast.Node
}

// Hops followed from a function: controller -> service -> repository -> client is three, so four leaves one to spare.
const maxCallDepth = 4

var validationKinds = []model.ValidationKind{model.ValidationKindURL, model.ValidationKindPath, model.ValidationKindID}

// Library checks that leave only an ObjectId or a UUID, by module and export or method name.
var idChecks = map[string]map[string]bool{
	"mongoose":        {"isValidObjectId": true, "isObjectIdOrHexString": true, "isValid": true},
	"mongodb":         {"isValid": true},
	"bson":            {"isValid": true},
	"validator":       {"isUUID": true, "isMongoId": true},
	"class-validator": {"isUUID": true, "isMongoId": true},
	"uuid":            {"validate": true},
}

var urlValueReaders = map[string]bool{"href": true, "toString": true}

// The recognisers are asked about a function's own code, so the facts about "the file under analysis" are neutral.
var noFileContext = &model.FileContext{
	IsTestSource:            false,
	UnderNonProductionGuard: func(*ast.Node) bool { return false },
}

var summariesByProgram = rule.NewKey[*functionSummaries](unitID + ".functionSummaries")

type functionSummaries struct {
	program       *rule.Program
	summaries     map[model.FunctionWithBody]*model.FunctionSummary
	localFacts    map[model.FunctionWithBody]*ownFacts
	validations   map[model.FunctionWithBody][]model.Validation
	libraryCalls  map[*ast.Node]*model.LibraryCall
	bodySummaries map[*ast.Node]*bodySummary
	syncNameFiles map[*ast.SourceFile]bool
}

func functionSummariesOf(program *compiler.Program) *functionSummaries {
	tracked := rule.ProgramOf(program)
	return summariesByProgram.InProgram(tracked, func() *functionSummaries {
		return functionSummariesCreateSummaries(tracked)
	})
}

// FunctionSummaries is functionSummaries.
func FunctionSummaries(program *compiler.Program) model.FunctionSummaries {
	return functionSummariesOf(program)
}

func functionSummariesCreateSummaries(program *rule.Program) *functionSummaries {
	reader := &functionSummaries{
		program:       program,
		summaries:     make(map[model.FunctionWithBody]*model.FunctionSummary),
		localFacts:    make(map[model.FunctionWithBody]*ownFacts),
		validations:   make(map[model.FunctionWithBody][]model.Validation),
		libraryCalls:  make(map[*ast.Node]*model.LibraryCall),
		syncNameFiles: make(map[*ast.SourceFile]bool),
		bodySummaries: summariesByChecker.InProgram(program, func() map[*ast.Node]*bodySummary {
			return make(map[*ast.Node]*bodySummary)
		}),
	}
	return reader
}

// libraryCall is the memoised library lookup the recognisers share.
func (reader *functionSummaries) libraryCall(call *ast.Node) *model.LibraryCall {
	if known, found := reader.libraryCalls[call]; found {
		return known
	}
	context := rule.NewContext(reader.program.Scan, reader.program, ast.GetSourceFileOfNode(call), "security")
	library := securitybindings.LibraryCall(call, context)
	reader.libraryCalls[call] = library
	return library
}

// The taint API the recognisers get: isContainedPath asks whether the resolve() root is client data; here a caller's
// argument is unknown.
type parameterTaint struct {
	reader *functionSummaries
}

func (taint parameterTaint) Trace(expression *ast.Node, _ model.SinkKind, _ *model.TaintParameterModel) *model.Trace {
	if !taint.reader.mentionsParameter(expression, 0) {
		return nil
	}
	return &model.Trace{
		Label: "parameter", SourceNode: expression, SourceKind: "parameter", Hops: 0, Whole: false,
		Shape: model.TraceShapeUnknown, Steps: []model.TraceStep{},
	}
}

func (parameterTaint) IsUntracedParameter(*ast.Node) bool { return false }

func (parameterTaint) UrlControl(*ast.Node) *model.UrlControl { return nil }

func (reader *functionSummaries) securityContext(fn model.FunctionWithBody) *model.SecurityRuleContext {
	return &model.SecurityRuleContext{
		Context:     rule.NewContext(reader.program.Scan, reader.program, ast.GetSourceFileOfNode(fn), "security"),
		FileContext: noFileContext,
		Taint:       parameterTaint{reader: reader},
		LibraryCall: reader.libraryCall,
	}
}

func (reader *functionSummaries) mentionsParameter(node *ast.Node, depth int) bool {
	value := strip(node)
	if value == nil || depth > 1 {
		return false
	}
	if ast.IsIdentifier(value) {
		var declaration *ast.Node
		if symbol := reader.program.Checker.GetSymbolAtLocation(value); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil {
			return false
		}
		if ast.IsParameterDeclaration(declaration) {
			return true
		}
		return isConst(declaration) && reader.mentionsParameter(declaration.Initializer(), depth+1)
	}
	return tsx.ForEachChildUntil(value, func(child *ast.Node) bool { return reader.mentionsParameter(child, depth) })
}

// CalleeOf is calleeOf.
func (reader *functionSummaries) CalleeOf(call *ast.Node) model.FunctionWithBody {
	declaration := ormormloop.SignatureDeclaration(call, reader.program.Checker)
	if !IsProjectFunction(declaration) {
		return nil
	}
	return declaration
}

func (reader *functionSummaries) SummaryOfCall(call *ast.Node) *model.FunctionSummary {
	return reader.SummaryOf(reader.CalleeOf(call))
}

func (reader *functionSummaries) SummaryOf(declaration *ast.Node) *model.FunctionSummary {
	if !IsProjectFunction(declaration) {
		return nil
	}
	if summary := reader.summaries[declaration]; summary != nil {
		return summary
	}
	summary := reader.createSummary(declaration)
	reader.summaries[declaration] = summary
	return summary
}

// The Go model stores the summary's fields as values, so they are computed together on first lookup. `validates`, which
// TypeScript reads lazily and only the security side reads, stays with validationsOf (ArgumentValidations).
func (reader *functionSummaries) createSummary(declaration model.FunctionWithBody) *model.FunctionSummary {
	summary := reader.effectsSummary(declaration)
	summary.MemberOnlyParameters = memberOnlyParametersOf(declaration, reader.program.Checker)
	return summary
}

func (reader *functionSummaries) effectsSummary(declaration model.FunctionWithBody) *model.FunctionSummary {
	summary := &model.FunctionSummary{Declaration: declaration, Complete: true,
		Queries: []model.Reached[model.QueryFact]{}, Blocking: []model.Reached[model.BlockingFact]{}}
	reader.reachableEffects(summary)
	return summary
}

// validatesOfCall is `summaryOfCall(call)?.validates ?? []`.
func (reader *functionSummaries) validatesOfCall(call *ast.Node) []model.Validation {
	callee := reader.CalleeOf(call)
	if callee == nil {
		return nil
	}
	return reader.validationsOf(callee)
}

// The function's own effects and the project functions it calls. Callbacks passed to calls run with the body, nested
// functions only stored or returned and catch blocks do not.
func (reader *functionSummaries) ownFacts(declaration model.FunctionWithBody) *ownFacts {
	if known := reader.localFacts[declaration]; known != nil {
		return known
	}
	body := summarize(declaration, reader.program.Checker, reader.program.FS, reader.bodySummaries)
	facts := &ownFacts{}
	for _, operation := range body.operations {
		kind := "db"
		if operation.family == "redis" || operation.family == "queue" {
			kind = operation.family
		}
		facts.queries = append(facts.queries, model.QueryFact{
			EffectSite: operation.EffectSite, Kind: kind, Family: operation.family, Label: operation.label, QueryBehavior: operation.QueryBehavior,
		})
	}
	seen := make(map[model.FunctionWithBody]bool)
	for _, callee := range body.callees {
		if !seen[callee] {
			seen[callee] = true
			facts.callees = append(facts.callees, callee)
		}
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) && node != declaration && !summarizeCallback(node, reader.program.Checker) {
			return
		}
		if ast.IsClassLike(node) || ast.IsCatchClause(node) {
			return
		}
		if ast.IsCallExpression(node) {
			if http := reader.httpCall(node); http != nil {
				facts.queries = append(facts.queries, *http)
			}
			if blocking := reader.blockingCall(node); blocking != nil {
				facts.blocking = append(facts.blocking, *blocking)
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(tsx.Unreparse(declaration.Body()))
	reader.localFacts[declaration] = facts
	return facts
}

var lifecycleHookName = regexp.MustCompile(`^(?:before|after)(?:Create|Update|Save|Upsert|Delete|Destroy|Remove|Insert|Validate)$`)

// Both walks must skip stored lifecycle hooks, including the helpers and queries reached through them.
func summarizeCallback(node *ast.Node, typeChecker *checker.Checker) bool {
	if !runsWithBody(node) {
		return false
	}
	if !coresyntaxast.IsAsyncFunction(node) {
		return true
	}
	call := tsx.FindAncestor(node.Parent, ast.IsCallExpression)
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !lifecycleHookName.MatchString(callee.Name().Text()) {
		return true
	}
	// A project method can share a lifecycle name yet invoke its argument immediately.
	target := ormormloop.ServiceSignatureDeclaration(call, typeChecker)
	if target == nil || !IsProjectSource(ast.GetSourceFileOfNode(target)) {
		return false
	}
	return !ormormloop.IsProjectFunction(target) || !storesHook(target, call, node, typeChecker)
}

func storesHook(target, call, callback *ast.Node, typeChecker *checker.Checker) bool {
	index := slices.IndexFunc(tsx.Arguments(call), func(argument *ast.Node) bool { return tsx.SkipParentheses(argument) == callback })
	parameters := tsx.Parameters(target)
	if index < 0 || index >= len(parameters) || !ast.IsIdentifier(parameters[index].Name()) || !ast.IsBlock(target.Body()) {
		return false
	}
	uses := coresyntaxast.ReferencesOf(parameters[index].Name(), target.Body(), typeChecker)
	return len(uses) == 1 && isHookStorage(uses[0], target.Body(), typeChecker)
}

// A later statement could invoke the hook through the very field that received it.
func isHookStorage(use, body *ast.Node, typeChecker *checker.Checker) bool {
	statements := tsx.Statements(body)
	last := statements[len(statements)-1]
	if len(statements) > 1 && ast.IsReturnStatement(last) && last.Expression() != nil && last.Expression().Kind == ast.KindThisKeyword {
		last = statements[len(statements)-2]
	}
	if !ast.IsExpressionStatement(last) {
		return false
	}
	expression := last.Expression()
	if ast.IsCallExpression(expression) && use.Parent == expression {
		callee := tsx.Unreparse(expression.Expression())
		return ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "push" && typeChecker.IsArrayType(typeChecker.GetTypeAtLocation(callee.Expression()))
	}
	if !ast.IsBinaryExpression(expression) {
		return false
	}
	for ast.IsArrayLiteralExpression(use.Parent) || ast.IsPropertyAssignment(use.Parent) || ast.IsObjectLiteralExpression(use.Parent) {
		use = use.Parent
	}
	assignment := expression.AsBinaryExpression()
	if assignment.OperatorToken.Kind != ast.KindEqualsToken || assignment.Right != use || !ast.IsPropertyAccessExpression(assignment.Left) {
		return false
	}
	// A setter can call the hook immediately.
	field := typeChecker.GetSymbolAtLocation(assignment.Left.Name())
	return field != nil && field.Flags&ast.SymbolFlagsSetAccessor == 0
}

func effectLocation(call *ast.Node) model.EffectSite {
	location := perfanalysis.Location(call)
	return model.EffectSite{File: location.File, Line: location.Line, Column: location.Column}
}

func (reader *functionSummaries) httpCall(call *ast.Node) *model.QueryFact {
	target := queryloopsrequest.DescribeCall(call, nil, nil)
	if target == nil {
		return nil
	}
	context := rule.NewContext(reader.program.Scan, reader.program, ast.GetSourceFileOfNode(call), "performance")
	if target.Library == model.HttpLibraryFetch {
		if !queryloopsrequest.IsGlobalFetch(target.Receiver, context) {
			return nil
		}
	} else if !requestsql.IsDefaultAxios(target.Receiver, context) {
		return nil
	}
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	return &model.QueryFact{Kind: "http", Family: string(target.Library), Label: context.NodeText(callee), EffectSite: effectLocation(call)}
}

func (reader *functionSummaries) writesSyncName(file *ast.SourceFile) bool {
	mentions, known := reader.syncNameFiles[file]
	if !known {
		mentions = writesSyncName(file.Text())
		reader.syncNameFiles[file] = mentions
	}
	return mentions
}

func (reader *functionSummaries) blockingCall(call *ast.Node) *model.BlockingFact {
	typeChecker := reader.program.Checker
	if binding := requestnode.BlockingBinding(call, typeChecker); binding != nil {
		return &model.BlockingFact{Kind: binding.ModuleName, Label: binding.ModuleName + "." + binding.Method, EffectSite: effectLocation(call)}
	}
	name, ok := coresyntaxast.CalleeName(call, nil)
	if callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll); ast.IsIdentifier(callee) && reader.writesSyncName(ast.GetSourceFileOfNode(call)) {
		name = exportedName(callee, typeChecker)
	}
	if ok && asyncReplacements(name) != "" && isBcryptCall(call, typeChecker) {
		return &model.BlockingFact{Kind: "password-hash", Label: name, EffectSite: effectLocation(call)}
	}
	return nil
}

func (reader *functionSummaries) doesWork(declaration model.FunctionWithBody) bool {
	facts := reader.ownFacts(declaration)
	return len(facts.queries) > 0 || len(facts.blocking) > 0 || len(facts.callees) > 0
}

func (reader *functionSummaries) reachableEffects(summary *model.FunctionSummary) {
	visited := map[model.FunctionWithBody]bool{summary.Declaration: true}
	// Record one function's own effects and return the callees to follow from it next.
	expandEntry := func(entry frontierEntry, depth int) []frontierEntry {
		facts := reader.ownFacts(entry.declaration)
		for _, query := range facts.queries {
			if depth != 0 {
				query.IDParameter = nil
			}
			summary.Queries = append(summary.Queries, model.Reached[model.QueryFact]{Fact: query, Via: entry.via})
		}
		for _, blocking := range facts.blocking {
			summary.Blocking = append(summary.Blocking, model.Reached[model.BlockingFact]{Fact: blocking, Via: entry.via})
		}
		var next []frontierEntry
		for _, callee := range facts.callees {
			if visited[callee] {
				continue
			}
			if depth == maxCallDepth {
				if reader.doesWork(callee) {
					summary.Complete = false
				}
				continue
			}
			visited[callee] = true
			via := append(entry.via[:len(entry.via):len(entry.via)], functionLabel(callee))
			next = append(next, frontierEntry{declaration: callee, via: via})
		}
		return next
	}
	frontier := []frontierEntry{{declaration: summary.Declaration, via: []string{}}}
	for depth := 0; len(frontier) != 0; depth++ {
		var next []frontierEntry
		for _, entry := range frontier {
			next = append(next, expandEntry(entry, depth)...)
		}
		frontier = next
	}
	summary.Queries = distinctEffects(summary.Queries)
	summary.Blocking = distinctEffects(summary.Blocking)
}

// Validation
// ----------------------------------------------------------------------------------------------------

// parameterValidations judges which parameters a short function validates, and how.
func (reader *functionSummaries) parameterValidations(fn model.FunctionWithBody) []model.Validation {
	found := []model.Validation{}
	body := tsx.Unreparse(fn.Body())
	statements := 1
	if ast.IsBlock(body) {
		statements = len(tsx.Statements(body))
	}
	if statements > maxValidatorStatements {
		return found
	}
	for parameterIndex, parameter := range tsx.Parameters(fn) {
		if !ast.IsIdentifier(parameter.Name()) {
			continue
		}
		parameterSubject := reader.createSubject(fn, parameter, parameter.Name())
		if parameterSubject == nil {
			continue
		}
		for _, kind := range validationKinds {
			if mode := reader.validationMode(fn, parameterSubject, kind); mode != "" {
				found = append(found, model.Validation{ParameterIndex: parameterIndex, Kind: kind, Mode: mode})
			}
		}
	}
	return found
}

func (reader *functionSummaries) validationsOf(fn model.FunctionWithBody) []model.Validation {
	if known, found := reader.validations[fn]; found {
		return known
	}
	// A recursive call reads this while the function is being judged: no validation yet.
	reader.validations[fn] = []model.Validation{}
	found := reader.parameterValidations(fn)
	reader.validations[fn] = found
	reader.decideValidations(fn, found)
	return found
}

// Mutually recursive validators read each other's placeholder, so what the one asked second records depends on which
// was asked first. Shards ask in their own order; recording every result makes the engine analyse the program whole
// when two shards judged a function differently.
func (reader *functionSummaries) decideValidations(fn model.FunctionWithBody, found []model.Validation) {
	var decided strings.Builder
	for _, validation := range found {
		decided.WriteString(strconv.Itoa(validation.ParameterIndex) + ":" + string(validation.Kind) + ":" + string(validation.Mode) + "\n")
	}
	key := unitID + ".validations:" + ast.GetSourceFileOfNode(fn).FileName() + ":" + strconv.Itoa(fn.Pos())
	reader.program.Decide(key, decided.String())
}

// The parameter, and the consts in `fn` that parse it as a URL or resolve it as a path.
func (reader *functionSummaries) createSubject(fn model.FunctionWithBody, parameter *ast.Node, name *ast.Node) *subject {
	typeChecker := reader.program.Checker
	symbol := typeChecker.GetSymbolAtLocation(parameter.Name())
	if symbol == nil {
		return nil
	}
	parameterSubject := &subject{fn: fn, parameter: parameter, name: name, symbol: symbol}
	forEachOwnNode(fn, func(node *ast.Node) {
		if !isConst(node) {
			return
		}
		value := strip(node.Initializer())
		if value != nil && ast.IsNewExpression(value) && taintpath.IsUrlConstructor(strip(value.Expression()), typeChecker, "URL") {
			if first := astkit.Argument(value, 0); first != nil && reader.refersTo(first, symbol) {
				parameterSubject.urls = append(parameterSubject.urls, node.Name())
			}
		} else if reader.isPathResolve(value) {
			arguments := tsx.Arguments(value)
			if len(arguments) > 1 && slices.ContainsFunc(arguments[1:], func(argument *ast.Node) bool {
				return reader.refersTo(argument, symbol)
			}) {
				parameterSubject.paths = append(parameterSubject.paths, node.Name())
			}
		}
	})
	return parameterSubject
}

func (reader *functionSummaries) isPathResolve(node *ast.Node) bool {
	if node == nil || !ast.IsCallExpression(node) {
		return false
	}
	return PathCall(node, "resolve", &model.SecurityRuleContext{LibraryCall: reader.libraryCall})
}

func (reader *functionSummaries) refersTo(node *ast.Node, symbol *ast.Symbol) bool {
	value := strip(node)
	if value == nil {
		return false
	}
	if ast.IsIdentifier(value) {
		return reader.program.Checker.GetSymbolAtLocation(value) == symbol
	}
	return tsx.ForEachChildUntil(value, func(child *ast.Node) bool { return reader.refersTo(child, symbol) })
}

func (reader *functionSummaries) isParameterValue(node *ast.Node, parameterSubject *subject) bool {
	value := strip(node)
	return value != nil && ast.IsIdentifier(value) && reader.program.Checker.GetSymbolAtLocation(value) == parameterSubject.symbol
}

// returnedExpressionsOf is `isBlock(body) ? returnStatements(fn).map((statement) => statement.expression) : [body]`;
// a return without a value is nil.
func returnedExpressionsOf(fn model.FunctionWithBody) []*ast.Node {
	body := tsx.Unreparse(fn.Body())
	if !ast.IsBlock(body) {
		return []*ast.Node{body}
	}
	returned := []*ast.Node{}
	for _, statement := range ReturnStatements(fn) {
		returned = append(returned, tsx.Unreparse(statement.Expression()))
	}
	return returned
}

// validationMode is the mode of the validation, "" when the TypeScript returns undefined.
func (reader *functionSummaries) validationMode(fn model.FunctionWithBody, parameterSubject *subject, kind model.ValidationKind) model.ValidationMode {
	if kind == model.ValidationKindPath && len(parameterSubject.paths) == 0 {
		return ""
	}
	returned := returnedExpressionsOf(fn)
	if reader.returnsValidated(returned, parameterSubject, kind) {
		return model.ValidationModeReturns
	}
	if reader.throwsUnlessValid(fn, parameterSubject, kind) {
		return model.ValidationModeThrows
	}
	if reader.returnsTrueOnlyWhenValid(returned, parameterSubject, kind) {
		return model.ValidationModeBoolean
	}
	return ""
}

// Every returned value is a literal or the validated argument, and at least one is the argument.
func (reader *functionSummaries) returnsValidated(returned []*ast.Node, parameterSubject *subject, kind model.ValidationKind) bool {
	leaves := []*ast.Node{}
	for _, expression := range returned {
		if expression != nil {
			leaves = append(leaves, valueLeaves(expression)...)
		}
	}
	validated := 0
	for _, leaf := range leaves {
		if isLiteralValue(leaf) {
			continue
		}
		if reader.sanitizerCall(leaf, parameterSubject, kind) {
			validated++
			continue
		}
		value := reader.subjectValue(leaf, parameterSubject, kind)
		if value == nil || !reader.isValidAt(leaf, value, parameterSubject, kind) {
			return false
		}
		validated++
	}
	return validated > 0
}

// A leaf that is the argument or the URL or path made from it, as recognisers see it, or nil.
func (reader *functionSummaries) subjectValue(leaf *ast.Node, parameterSubject *subject, kind model.ValidationKind) *ast.Node {
	typeChecker := reader.program.Checker
	if ast.IsIdentifier(leaf) {
		symbol := typeChecker.GetSymbolAtLocation(leaf)
		if symbol == nil {
			return nil
		}
		if symbol == parameterSubject.symbol {
			return parameterSubject.name
		}
		var derived []*ast.Node
		switch kind {
		case model.ValidationKindURL:
			derived = parameterSubject.urls
		case model.ValidationKindPath:
			derived = parameterSubject.paths
		}
		for _, name := range derived {
			if typeChecker.GetSymbolAtLocation(name) == symbol {
				return name
			}
		}
		declaration := symbol.ValueDeclaration
		// `const safe = sanitize(input); return safe;`
		if declaration != nil && isConst(declaration) && reader.sanitizerCall(declaration.Initializer(), parameterSubject, kind) {
			return leaf
		}
		return nil
	}
	if kind != model.ValidationKindURL {
		return nil
	}
	urlReader := leaf
	if ast.IsCallExpression(leaf) {
		urlReader = strip(leaf.Expression())
	}
	if !ast.IsPropertyAccessExpression(urlReader) || !urlValueReaders[urlReader.Name().Text()] {
		return nil
	}
	owner := strip(urlReader.Expression())
	if !ast.IsIdentifier(owner) {
		return nil
	}
	for _, name := range parameterSubject.urls {
		if reader.sameSymbol(name, owner) {
			return name
		}
	}
	return nil
}

func (reader *functionSummaries) sameSymbol(left *ast.Node, right *ast.Node) bool {
	symbol := reader.program.Checker.GetSymbolAtLocation(left)
	return symbol != nil && symbol == reader.program.Checker.GetSymbolAtLocation(right)
}

// Every normal exit, including falling off the end, is reached only with a valid argument.
func (reader *functionSummaries) throwsUnlessValid(fn model.FunctionWithBody, parameterSubject *subject, kind model.ValidationKind) bool {
	body := tsx.Unreparse(fn.Body())
	if !ast.IsBlock(body) {
		return reader.validatorCall(body, parameterSubject, kind, []model.ValidationMode{model.ValidationModeThrows})
	}
	exits := ReturnStatements(fn)
	if fallsThrough(body) {
		exits = append(exits, endOfBodySink(fn, body))
	}
	return len(exits) > 0 && !slices.ContainsFunc(exits, func(exit *ast.Node) bool {
		return !((ast.IsReturnStatement(exit) && exit.Expression() != nil &&
			reader.validatorCall(exit.Expression(), parameterSubject, kind, []model.ValidationMode{model.ValidationModeThrows})) ||
			reader.isGuardedExit(exit, parameterSubject, kind))
	})
}

// Every return is `false`, or a true value reached only with a valid argument.
func (reader *functionSummaries) returnsTrueOnlyWhenValid(returned []*ast.Node, parameterSubject *subject, kind model.ValidationKind) bool {
	confirming := 0
	for _, expression := range returned {
		var value *ast.Node
		if expression != nil {
			value = strip(expression)
		}
		if value == nil || isBooleanLiteral(value, false) {
			continue
		}
		confirming++
		if isBooleanLiteral(value, true) {
			if !reader.isGuardedExit(value, parameterSubject, kind) {
				return false
			}
		} else if !reader.validatorCall(value, parameterSubject, kind, []model.ValidationMode{model.ValidationModeBoolean}) &&
			!reader.isGuardedExit(whenTrueSink(value), parameterSubject, kind) {
			return false
		}
	}
	return confirming > 0
}

func (reader *functionSummaries) isGuardedExit(sink *ast.Node, parameterSubject *subject, kind model.ValidationKind) bool {
	var values []*ast.Node
	switch kind {
	case model.ValidationKindURL:
		values = append([]*ast.Node{parameterSubject.name}, parameterSubject.urls...)
	case model.ValidationKindPath:
		values = parameterSubject.paths
	default:
		values = []*ast.Node{parameterSubject.name}
	}
	return slices.ContainsFunc(values, func(value *ast.Node) bool {
		return reader.isValidAt(sink, value, parameterSubject, kind)
	}) || reader.projectGuarded(sink, parameterSubject, kind)
}

// The recogniser of the kind's sink accepts `value` at `sink`, or a project validator was called on the argument.
func (reader *functionSummaries) isValidAt(sink *ast.Node, value *ast.Node, parameterSubject *subject, kind model.ValidationKind) bool {
	if reader.projectGuarded(sink, parameterSubject, kind) {
		return true
	}
	if kind == model.ValidationKindPath {
		return IsContainedPath(sink, value, reader.securityContext(parameterSubject.fn))
	}
	if kind == model.ValidationKindURL {
		if value == parameterSubject.name {
			return IsRelativeRedirect(sink, value, reader.securityContext(parameterSubject.fn))
		}
		return IsAllowedHost(sink, value, reader.securityContext(parameterSubject.fn), false, nil)
	}
	typeChecker := reader.program.Checker
	if value != parameterSubject.name || !ast.IsIdentifier(value) {
		return false
	}
	return taintpath.IsGuardedUse(value, sink, typeChecker, false, "") ||
		taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
			return truth && reader.isIdCheck(condition, parameterSubject)
		})
}

func (reader *functionSummaries) projectGuarded(sink *ast.Node, parameterSubject *subject, kind model.ValidationKind) bool {
	return taintpath.IsGuardedByCondition(sink, func(condition *ast.Node, truth bool) bool {
		return truth && reader.validatorCall(condition, parameterSubject, kind,
			[]model.ValidationMode{model.ValidationModeBoolean, model.ValidationModeThrows})
	}) || reader.summariesPrecededByAssertion(sink, parameterSubject, kind)
}

// `assertSafe(input);` as an earlier statement of an enclosing block.
func (reader *functionSummaries) summariesPrecededByAssertion(sink *ast.Node, parameterSubject *subject, kind model.ValidationKind) bool {
	for child, parent := sink, tsx.Parent(sink); parent != nil && !ast.IsFunctionLike(child); child, parent = parent, tsx.Parent(parent) {
		if !ast.IsBlock(parent) {
			continue
		}
		statements := tsx.Statements(parent)
		// statements.slice(0, statements.findIndex(...)): an index of -1 drops the last statement.
		end := slices.Index(statements, child)
		if end < 0 {
			end = max(len(statements)-1, 0)
		}
		if slices.ContainsFunc(statements[:end], func(statement *ast.Node) bool {
			return ast.IsExpressionStatement(statement) &&
				reader.validatorCall(statement.Expression(), parameterSubject, kind, []model.ValidationMode{model.ValidationModeThrows})
		}) {
			return true
		}
	}
	return false
}

func (reader *functionSummaries) sanitizerCall(node *ast.Node, parameterSubject *subject, kind model.ValidationKind) bool {
	return reader.validatorCall(node, parameterSubject, kind, []model.ValidationMode{model.ValidationModeReturns})
}

// A call of a project function that validates the argument for `kind` in one of `modes`.
func (reader *functionSummaries) validatorCall(node *ast.Node, parameterSubject *subject, kind model.ValidationKind, modes []model.ValidationMode) bool {
	call := strip(node)
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	callee := reader.CalleeOf(call)
	if callee == nil {
		return false
	}
	return slices.ContainsFunc(reader.validationsOf(callee), func(validation model.Validation) bool {
		return validation.Kind == kind && slices.Contains(modes, validation.Mode) &&
			reader.isParameterValue(astkit.Argument(call, validation.ParameterIndex), parameterSubject)
	})
}

func (reader *functionSummaries) isIdCheck(condition *ast.Node, parameterSubject *subject) bool {
	call := strip(condition)
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 || !reader.isParameterValue(astkit.Argument(call, 0), parameterSubject) {
		return false
	}
	library := reader.libraryCall(call)
	if library == nil || library.Module == nil || *library.Module == "" {
		return false
	}
	segments := strings.Split(*library.Module, "/")
	root, rest := segments[0], segments[1:]
	// `import isUUID from 'validator/lib/isUUID'`
	var name string
	switch {
	case library.Method != nil:
		name = *library.Method
	case library.Exported != nil && *library.Exported == "default":
		if len(rest) == 0 {
			return false
		}
		name = rest[len(rest)-1]
	case library.Exported != nil:
		name = *library.Exported
	default:
		return false
	}
	return idChecks[root][name]
}

// One entry per call site, even when two call paths reach it.
func distinctEffects[Fact model.QueryFact | model.BlockingFact](effects []model.Reached[Fact]) []model.Reached[Fact] {
	seen := make(map[string]bool)
	distinct := effects[:0]
	for _, effect := range effects {
		var site model.EffectSite
		var label string
		switch fact := any(effect.Fact).(type) {
		case model.QueryFact:
			site, label = fact.EffectSite, fact.Label
		case model.BlockingFact:
			site, label = fact.EffectSite, fact.Label
		}
		key := site.File + ":" + jskit.NumberToString(float64(site.Line)) + ":" + jskit.NumberToString(float64(site.Column)) + ":" + label
		if !seen[key] {
			seen[key] = true
			distinct = append(distinct, effect)
		}
	}
	return distinct
}
