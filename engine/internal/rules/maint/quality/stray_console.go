package quality

import (
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/analysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// consoleMethods is CONSOLE_METHODS: strayConsoleMethods of lib/shared/reporting/stray-console-methods.ts, which stays
// in Node.
var consoleMethods = map[string]bool{"log": true, "info": true, "debug": true, "warn": true, "error": true, "trace": true, "dir": true, "table": true}

// Output of these methods goes to stderr; the rest goes to stdout.
var stderrMethods = map[string]bool{"warn": true, "error": true, "trace": true}

var (
	// Files that are run once by hand or by a tool, where printing is the point. Matched against the
	// project-relative path the scan reports, so directories above the project root never count.
	nonProductionPath = jsre.MustCompile(`(?:^|\/)(?:seeds?|seeders?|migrations?|scripts?|bin|cli|commands?|tools?|dev-?env|bench|benchmarks?|examples?|playground|stories)\/|(?:^|\/)(?:[\w.-]*[.-])?(?:migrations?|migrate)\.[cm]?[jt]s$|(?:^|\/)(?:[\w.]+-)?migrations?-(?:runner|scripts?)\/|(?:^|\/)benchmarks?\.[cm]?[jt]sx?$|\.stories\.[cm]?[jt]sx?$|\.config\.[cm]?[jt]sx?$|\.d\.[cm]?ts$`, "i")
	// Frontend folders hold code that runs in a browser, which this rule leaves alone.
	frontendPath             = jsre.MustCompile(`(?:^|\/)(?:client|frontend|web|browser|public|static|ui|components|views|hooks|composables)\/`, "i")
	loggerFileName           = jsre.MustCompile(`^(?:logger|log|logging|[\w-]*[.-]logger)$`, "i")
	loggerImplementationName = jsre.MustCompile(`^(?:log|logger|createLogger|makeLogger|getLogger|\w*Logger)$`, "i")
	logWrapperName           = jsre.MustCompile(`^log(?:[A-Z_]\w*)?$`, "")
	bracketTag               = jsre.MustCompile(`\[[^\]]*\]`, "g")
	word                     = jsre.MustCompile(`[A-Za-z]{2,}`, "")
	devWhenTrue              = jsre.MustCompile(`^(?:__DEV__|import\.meta\.env\.DEV|process\.env\.NODE_ENV!==?['"]production['"]|process\.env\.NODE_ENV===?['"](?:development|dev)['"])$`, "")
	devWhenFalse             = jsre.MustCompile(`^(?:import\.meta\.env\.PROD|process\.env\.NODE_ENV===?['"]production['"]|process\.env\.NODE_ENV!==?['"](?:development|dev)['"])$`, "")
	fileExtension            = jsre.MustCompile(`\.[^.]+$`, "")
	whitespaceRun            = jsre.MustCompile(`\s+`, "g")
	oxlintReasonSeparator    = jsre.MustCompile(`\s--?(?:\s|$)`, "")
	oxlintDisableNextLine    = jsre.MustCompile(`^\s*oxlint-disable-next-line\s(.*)$`, "")
	oxlintRuleListSeparator  = jsre.MustCompile(`[\s,]+`, "")
	browserGlobals           = map[string]bool{"window": true, "document": true}
	lastResortEvents         = map[string]bool{"uncaughtException": true, "unhandledRejection": true, "uncaughtExceptionMonitor": true}
	errorBoundaryMethods     = map[string]bool{"componentDidCatch": true, "getDerivedStateFromError": true}
	processListenerMethods   = []string{"on", "once", "addListener"}
	promiseContinuations     = map[string]bool{"then": true, "catch": true, "finally": true}
	conditionalOperatorKinds = []ast.Kind{ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken}
)

// devPolarity is the DevPolarity union of the TS; "" is undefined.
type devPolarity string

const (
	devWhenTruePolarity  devPolarity = "dev-when-true"
	devWhenFalsePolarity devPolarity = "dev-when-false"
)

// fixableMethods is FIXABLE_METHODS; "" for a method without an entry.
func fixableMethods(method string) string {
	switch method {
	case "log", "info":
		return "info"
	case "debug":
		return "debug"
	case "warn":
		return "warn"
	case "error":
		return "error"
	}
	return ""
}

// nestMethods is NEST_METHODS.
func nestMethods(method string) string {
	switch method {
	case "log", "info":
		return "log"
	case "debug":
		return "debug"
	case "warn":
		return "warn"
	case "error":
		return "error"
	}
	return ""
}

// hoistedBindingCache is the `hoistedBindings` WeakMap of the TS (each hoisted name is visible throughout the scope),
// kept per entry call instead of per process: programs run on parallel goroutines and a scope node belongs to one file.
type hoistedBindingCache map[*ast.Node]map[string]bool

func bindingHasName(name *ast.Node, target string) bool {
	if ast.IsIdentifier(name) {
		return name.Text() == target
	}
	for _, element := range name.Elements() {
		// Array binding holes are nameless binding elements in typescript-go.
		if ast.IsOmittedExpression(element) || element.Name() == nil {
			continue
		}
		if bindingHasName(element.Name(), target) {
			return true
		}
	}
	return false
}

func statementDeclaresName(statement *ast.Node, target string) bool {
	if browserGlobals[target] && tsx.HasModifier(statement, ast.KindDeclareKeyword) {
		return false
	}
	if ast.IsVariableStatement(statement) {
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if bindingHasName(declaration.Name(), target) {
				return true
			}
		}
		return false
	}
	if (ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement)) && statement.Name() != nil {
		return statement.Name().Text() == target
	}
	if ast.IsImportDeclaration(statement) {
		importClause := statement.AsImportDeclaration().ImportClause
		if importClause != nil && !importClause.IsTypeOnly() {
			return slices.Contains(valueBindingNames(importClause), target)
		}
	}
	return false
}

// `var` is hoisted to the enclosing function or file, even from a nested block. The walk keeps an
// explicit stack, since a function body can hold an operator chain thousands deep.
func declaresHoistedBinding(hoisted hoistedBindingCache, scope *ast.Node, target string) bool {
	bindings, found := hoisted[scope]
	if !found {
		bindings = map[string]bool{}
	}
	if cached, known := bindings[target]; known {
		return cached
	}
	declares := maintanalysis.SearchNodes(scope, func(node *ast.Node) model.WalkStep {
		if node == scope {
			return model.WalkStepContinue
		}
		if ast.IsFunctionLike(node) || ast.IsClassStaticBlockDeclaration(node) {
			return model.WalkStepSkipChildren
		}
		parent := tsx.Parent(node)
		hoistsTarget := ast.IsVariableDeclaration(node) &&
			ast.IsVariableDeclarationList(parent) &&
			!coresyntaxast.HasBitFlag(parent.LoadFlags(), ast.NodeFlagsBlockScoped) &&
			!(browserGlobals[target] && tsx.HasModifier(tsx.Parent(parent), ast.KindDeclareKeyword)) &&
			bindingHasName(node.Name(), target)
		if hoistsTarget {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
	bindings[target] = declares
	hoisted[scope] = bindings
	return declares
}

func clauseDeclaresName(caseBlock *ast.Node, target string) bool {
	for _, clause := range caseBlock.AsCaseBlock().Clauses.Nodes {
		for _, statement := range clause.Statements() {
			if statementDeclaresName(statement, target) {
				return true
			}
		}
	}
	return false
}

func hasParameterNamed(function *ast.Node, target string) bool {
	for _, parameter := range tsx.Parameters(function) {
		if bindingHasName(parameter.Name(), target) {
			return true
		}
	}
	return false
}

func declarationListHasName(list *ast.Node, target string) bool {
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if bindingHasName(declaration.Name(), target) {
			return true
		}
	}
	return false
}

// stopAt is nil for the TS default of undefined.
func hasLocalBinding(hoisted hoistedBindingCache, node *ast.Node, target string, stopAt *ast.Node) bool {
	declares := func(statement *ast.Node) bool { return statementDeclaresName(statement, target) }
	for current := tsx.Parent(node); current != nil && current != stopAt; current = tsx.Parent(current) {
		if (ast.IsFunctionExpression(current) || ast.IsClassExpression(current)) && current.Name() != nil && current.Name().Text() == target {
			return true
		}
		if (ast.IsFunctionLike(current) || ast.IsClassStaticBlockDeclaration(current) || ast.IsSourceFile(current)) &&
			declaresHoistedBinding(hoisted, current, target) {
			return true
		}
		if (ast.IsBlock(current) || ast.IsModuleBlock(current) || ast.IsSourceFile(current)) && slices.ContainsFunc(tsx.Statements(current), declares) {
			return true
		}
		if ast.IsCaseBlock(current) && clauseDeclaresName(current, target) {
			return true
		}
		if ast.IsFunctionLike(current) && hasParameterNamed(current, target) {
			return true
		}
		if ast.IsCatchClause(current) {
			variableDeclaration := current.AsCatchClause().VariableDeclaration
			if variableDeclaration != nil && bindingHasName(variableDeclaration.Name(), target) {
				return true
			}
		}
		if ast.IsForStatement(current) || ast.IsForOfStatement(current) || ast.IsForInStatement(current) {
			initializer := current.Initializer()
			if initializer != nil && ast.IsVariableDeclarationList(initializer) && declarationListHasName(initializer, target) {
				return true
			}
		}
	}
	return false
}

// consoleMethodOf returns the console method a call invokes; ok is false (undefined in TypeScript) otherwise.
func consoleMethodOf(hoisted hoistedBindingCache, node *ast.Node) (method string, ok bool) {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
		return "", false
	}
	access := tsx.Unreparse(node.Expression())
	expression, name := tsx.Unreparse(access.Expression()), access.Name()
	if !ast.IsIdentifier(expression) || expression.Text() != "console" {
		return "", false
	}
	if !consoleMethods[name.Text()] || hasLocalBinding(hoisted, node, "console", nil) {
		return "", false
	}
	return name.Text(), true
}

// loggerCandidateName is "" where the TS returns undefined (an identifier name is never empty).
func loggerCandidateName(node *ast.Node) string {
	if (ast.IsFunctionDeclaration(node) ||
		ast.IsFunctionExpression(node) ||
		ast.IsClassDeclaration(node) ||
		ast.IsClassExpression(node) ||
		ast.IsMethodDeclaration(node) ||
		ast.IsVariableDeclaration(node) ||
		ast.IsPropertyAssignment(node) ||
		ast.IsPropertyDeclaration(node)) &&
		node.Name() != nil && ast.IsIdentifier(node.Name()) {
		return node.Name().Text()
	}
	return ""
}

// A file that defines a logger is the one place allowed to reach the console.
func definesLogger(sourceFile *ast.SourceFile, file string) bool {
	segments := strings.Split(system.NormalizeSlashes(file), "/")
	baseName := fileExtension.Replace(segments[len(segments)-1], func(*jsre.Match) string { return "" })
	if loggerFileName.Test(baseName) {
		return true
	}
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		if ast.IsFunctionDeclaration(statement) || ast.IsClassDeclaration(statement) {
			return loggerImplementationName.Test(loggerCandidateName(statement))
		}
		if !ast.IsVariableStatement(statement) || !tsx.HasModifier(statement, ast.KindExportKeyword) {
			return false
		}
		return slices.ContainsFunc(statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes, func(declaration *ast.Node) bool {
			return loggerImplementationName.Test(loggerCandidateName(declaration))
		})
	})
}

func unwrapParentheses(expression *ast.Node) *ast.Node {
	if ast.IsParenthesizedExpression(expression) {
		return unwrapParentheses(tsx.Unreparse(expression.Expression()))
	}
	return expression
}

func isStaticReadonlyFalse(member *ast.Node, name string) bool {
	return ast.IsPropertyDeclaration(member) &&
		ast.IsIdentifier(member.Name()) &&
		member.Name().Text() == name &&
		tsx.HasModifier(member, ast.KindStaticKeyword) &&
		tsx.HasModifier(member, ast.KindReadonlyKeyword) &&
		member.Initializer() != nil && member.Initializer().Kind == ast.KindFalseKeyword
}

// A logging switch fixed at `false` in this file (`const DEBUG = false`, `static readonly LOG = false`) never runs
// the code it guards. Neither form can be reassigned, so the literal is the value at every read.
func isConstantFalse(hoisted hoistedBindingCache, expression *ast.Node, sourceFile *ast.SourceFile) bool {
	if ast.IsIdentifier(expression) {
		return !hasLocalBinding(hoisted, expression, expression.Text(), sourceFile.AsNode()) &&
			slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
				if !ast.IsVariableStatement(statement) {
					return false
				}
				declarationList := statement.AsVariableStatement().DeclarationList
				if !coresyntaxast.HasBitFlag(declarationList.LoadFlags(), ast.NodeFlagsConst) {
					return false
				}
				return slices.ContainsFunc(declarationList.AsVariableDeclarationList().Declarations.Nodes, func(declaration *ast.Node) bool {
					return ast.IsIdentifier(declaration.Name()) &&
						declaration.Name().Text() == expression.Text() &&
						declaration.Initializer() != nil && declaration.Initializer().Kind == ast.KindFalseKeyword
				})
			})
	}
	if !ast.IsPropertyAccessExpression(expression) || !ast.IsIdentifier(tsx.Unreparse(expression.Expression())) {
		return false
	}
	owner := tsx.Unreparse(expression.Expression())
	className := owner.Text()
	if hasLocalBinding(hoisted, owner, className, sourceFile.AsNode()) {
		return false
	}
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsClassDeclaration(statement) &&
			statement.Name() != nil && statement.Name().Text() == className &&
			slices.ContainsFunc(statement.Members(), func(member *ast.Node) bool {
				return isStaticReadonlyFalse(member, expression.Name().Text())
			})
	})
}

// devPolarityOf is devPolarity of the TS; "" is undefined.
func devPolarityOf(hoisted hoistedBindingCache, condition *ast.Node, sourceFile *ast.SourceFile) devPolarity {
	expression := unwrapParentheses(condition)
	if ast.IsPrefixUnaryExpression(expression) && expression.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken {
		inner := devPolarityOf(hoisted, tsx.Unreparse(expression.AsPrefixUnaryExpression().Operand), sourceFile)
		if inner == "" {
			return ""
		}
		if inner == devWhenTruePolarity {
			return devWhenFalsePolarity
		}
		return devWhenTruePolarity
	}
	if ast.IsBinaryExpression(expression) {
		binary := expression.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		sides := []devPolarity{
			devPolarityOf(hoisted, tsx.Unreparse(binary.Left), sourceFile),
			devPolarityOf(hoisted, tsx.Unreparse(binary.Right), sourceFile),
		}
		if operator == ast.KindAmpersandAmpersandToken && slices.Contains(sides, devWhenTruePolarity) {
			return devWhenTruePolarity
		}
		if operator == ast.KindBarBarToken && slices.Contains(sides, devWhenFalsePolarity) {
			return devWhenFalsePolarity
		}
		if operator == ast.KindBarBarToken && sides[0] == devWhenTruePolarity && sides[1] == devWhenTruePolarity {
			return devWhenTruePolarity
		}
	}
	if isConstantFalse(hoisted, expression, sourceFile) {
		return devWhenTruePolarity
	}
	text := whitespaceRun.Replace(tsx.Text(sourceFile, expression), func(*jsre.Match) string { return "" })
	if devWhenTrue.Test(text) {
		return devWhenTruePolarity
	}
	if devWhenFalse.Test(text) {
		return devWhenFalsePolarity
	}
	return ""
}

func isInDevGuard(hoisted hoistedBindingCache, node *ast.Node, sourceFile *ast.SourceFile) bool {
	for child, parent := node, tsx.Parent(node); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsIfStatement(parent) && child != tsx.Unreparse(parent.Expression()) {
			polarity := devPolarityOf(hoisted, tsx.Unreparse(parent.Expression()), sourceFile)
			expected := devWhenFalsePolarity
			if child == parent.AsIfStatement().ThenStatement {
				expected = devWhenTruePolarity
			}
			if polarity == expected {
				return true
			}
		} else if ast.IsConditionalExpression(parent) && child != parent.AsConditionalExpression().Condition {
			conditional := parent.AsConditionalExpression()
			polarity := devPolarityOf(hoisted, tsx.Unreparse(conditional.Condition), sourceFile)
			expected := devWhenFalsePolarity
			if child == conditional.WhenTrue {
				expected = devWhenTruePolarity
			}
			if polarity == expected {
				return true
			}
		} else if ast.IsBinaryExpression(parent) && child == parent.AsBinaryExpression().Right {
			binary := parent.AsBinaryExpression()
			if (binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken &&
				devPolarityOf(hoisted, tsx.Unreparse(binary.Left), sourceFile) == devWhenTruePolarity) ||
				(binary.OperatorToken.Kind == ast.KindBarBarToken &&
					devPolarityOf(hoisted, tsx.Unreparse(binary.Left), sourceFile) == devWhenFalsePolarity) {
				return true
			}
		}
	}
	return false
}

func isInsideLoggerImplementationOrBoundary(node *ast.Node) bool {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		name := loggerCandidateName(current)
		if name != "" && (loggerImplementationName.Test(name) || errorBoundaryMethods[name]) {
			return true
		}
	}
	return false
}

// `function logServer(event) { console.log(`[server] ${event}`) }` is the project's logger under its own name: it
// is named for logging and prints what its caller hands it, adding no words of its own.
func isInsideLogWrapper(node *ast.Node) bool {
	wrapper := tsx.FindAncestor(node, ast.IsFunctionDeclaration)
	if wrapper == nil || wrapper.Name() == nil || !logWrapperName.Test(wrapper.Name().Text()) {
		return false
	}
	forwardsParameter := false
	for _, argument := range tsx.Arguments(node) {
		if addsWords(argument) {
			return false
		}
		forwardsParameter = forwardsParameter || maintanalysis.SearchNodes(argument, func(candidate *ast.Node) model.WalkStep {
			if ast.IsIdentifier(candidate) && hasParameterNamed(wrapper, candidate.Text()) {
				return model.WalkStepStop
			}
			return model.WalkStepContinue
		})
	}
	return forwardsParameter
}

// Whether literal text in a console argument says something itself, beyond `[tags]` and punctuation.
func addsWords(argument *ast.Node) bool {
	literals := []string{}
	if ast.IsStringLiteralLike(argument) {
		literals = append(literals, argument.Text())
	}
	if ast.IsTemplateExpression(argument) {
		template := argument.AsTemplateExpression()
		literals = append(literals, template.Head.Text())
		for _, span := range template.TemplateSpans.Nodes {
			literals = append(literals, span.AsTemplateSpan().Literal.Text())
		}
	}
	return slices.ContainsFunc(literals, func(literal string) bool {
		return word.Test(bracketTag.Replace(literal, func(*jsre.Match) string { return "" }))
	})
}

func isProcessEventHandler(function *ast.Node) bool {
	call := tsx.Parent(function)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return false
	}
	access := tsx.Unreparse(call.Expression())
	expression, name := tsx.Unreparse(access.Expression()), access.Name()
	if !ast.IsIdentifier(expression) || expression.Text() != "process" {
		return false
	}
	if !slices.Contains(processListenerMethods, name.Text()) {
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	event := tsx.Unreparse(arguments[0])
	return ast.IsStringLiteralLike(event) && lastResortEvents[event.Text()]
}

func unwrapStatementExpression(expression *ast.Node) *ast.Node {
	unwrapped := unwrapParentheses(expression)
	if ast.IsVoidExpression(unwrapped) || ast.IsAwaitExpression(unwrapped) {
		return unwrapStatementExpression(tsx.Unreparse(unwrapped.Expression()))
	}
	return unwrapped
}

// `main().catch(error => console.error(error))` as a top-level statement reports why the program died.
func isProgramEntryCatch(node *ast.Node, sourceFile *ast.SourceFile) bool {
	catchCall := tsx.FindAncestor(node, func(candidate *ast.Node) bool {
		if !ast.IsCallExpression(candidate) || !ast.IsPropertyAccessExpression(tsx.Unreparse(candidate.Expression())) {
			return false
		}
		if tsx.Unreparse(candidate.Expression()).Name().Text() != "catch" {
			return false
		}
		return slices.ContainsFunc(tsx.Arguments(candidate), func(argument *ast.Node) bool {
			return argument.Pos() <= node.Pos() && node.End() <= argument.End()
		})
	})
	if catchCall == nil {
		return false
	}
	statement := tsx.FindAncestor(catchCall, func(candidate *ast.Node) bool { return candidate.Parent == sourceFile.AsNode() })
	return statement != nil && ast.IsExpressionStatement(statement) &&
		unwrapStatementExpression(tsx.Unreparse(statement.Expression())) == catchCall
}

func isLastResortReport(node *ast.Node, sourceFile *ast.SourceFile) bool {
	handler := tsx.FindAncestor(node, ast.IsFunctionLike)
	if handler != nil && isProcessEventHandler(handler) {
		return true
	}
	return isProgramEntryCatch(node, sourceFile)
}

// A framework's one place for failed requests: `app.onError(handler)`, or `onError(handler)` listed in `interceptors`.
func isCentralErrorHandler(node *ast.Node) bool {
	handler := tsx.FindAncestor(node, ast.IsFunctionLike)
	if handler == nil || !ast.IsCallExpression(tsx.Parent(handler)) {
		return false
	}
	registration := tsx.Parent(handler)
	callee := tsx.Unreparse(registration.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text() == "onError"
	}
	list := tsx.Parent(registration)
	if !ast.IsIdentifier(callee) || callee.Text() != "onError" || !ast.IsArrayLiteralExpression(list) {
		return false
	}
	property := tsx.Parent(list)
	return ast.IsPropertyAssignment(property) && strings.HasSuffix(jskit.ToLowerCase(property.Name().Text()), "interceptors")
}

func isServerCode(fileSystem vfs.FS, sourceFile *ast.SourceFile, options *core.CompilerOptions) bool {
	// TODO(H-shared-misc): the TS passes `{ getCompilerOptions: () => options }` as the program. ClassifyExecutionContext
	// takes a *compiler.Program and reads only its options, so a DOM-only tsconfig is not seen here until the unit
	// offers a variant taking *core.CompilerOptions (see the request file of R-maint-quality).
	_ = options
	runtime := sharedmisc.ClassifyExecutionContext(fileSystem, sourceFile, nil).Runtime
	// 'unknown' files give no sign of where the output goes, so they are left alone.
	return runtime == sharedmisc.RuntimeNodeServer
}

func isProcessMember(node *ast.Node, member string) bool {
	return ast.IsPropertyAccessExpression(node) &&
		ast.IsIdentifier(tsx.Unreparse(node.Expression())) &&
		tsx.Unreparse(node.Expression()).Text() == "process" &&
		node.Name().Text() == member
}

func isBrowserGlobalUse(hoisted hoistedBindingCache, node *ast.Node) bool {
	return ast.IsIdentifier(node) &&
		browserGlobals[node.Text()] &&
		ast.IsPropertyAccessExpression(tsx.Parent(node)) &&
		tsx.Unreparse(tsx.Parent(node).Expression()) == node &&
		!hasLocalBinding(hoisted, node, node.Text(), nil)
}

func isProcessExitStatement(statement *ast.Node) bool {
	return ast.IsExpressionStatement(statement) &&
		ast.IsCallExpression(tsx.Unreparse(statement.Expression())) &&
		isProcessMember(tsx.Unreparse(tsx.Unreparse(statement.Expression()).Expression()), "exit")
}

func isProcessSignalRegistration(node *ast.Node) bool {
	if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) {
		return false
	}
	access := tsx.Unreparse(node.Expression())
	expression, name := tsx.Unreparse(access.Expression()), access.Name()
	return ast.IsIdentifier(expression) && expression.Text() == "process" && slices.Contains(processListenerMethods, name.Text())
}

// An exit inside a branch only ends the process on some runs, so the server may stay up.
func isConditionalBranch(node *ast.Node) bool {
	return ast.IsIfStatement(node) ||
		ast.IsConditionalExpression(node) ||
		(ast.IsBinaryExpression(node) && slices.Contains(conditionalOperatorKinds, node.AsBinaryExpression().OperatorToken.Kind))
}

// A function that runs as the statement executes: an immediately invoked one, or the continuation of a promise the
// statement started. A callback handed to a timer or an event emitter may never run, so an exit inside it proves nothing.
func runsWithModuleBody(function *ast.Node) bool {
	if !ast.IsFunctionLike(function) {
		return false
	}
	parent := tsx.Parent(function)
	for ast.IsParenthesizedExpression(parent) {
		parent = tsx.Parent(parent)
	}
	if !ast.IsCallExpression(parent) {
		return false
	}
	if ast.SkipOuterExpressions(parent.Expression(), ast.OEKAll) == function {
		return true
	}
	callee := tsx.Unreparse(parent.Expression())
	return ast.IsPropertyAccessExpression(callee) && promiseContinuations[callee.Name().Text()]
}

// A module that exports nothing and ends the process from its own top-level code (`main().then(code =>
// process.exit(code))`) is a program run from a terminal. A shutdown hook in a server entry does not count.
func exitsFromModuleBody(sourceFile *ast.SourceFile) bool {
	statements := tsx.Statements(sourceFile.AsNode())
	exportsSomething := slices.ContainsFunc(statements, func(statement *ast.Node) bool {
		return ast.IsExportDeclaration(statement) ||
			ast.IsExportAssignment(statement) ||
			tsx.HasModifier(statement, ast.KindExportKeyword)
	})
	if exportsSomething {
		return false
	}
	return slices.ContainsFunc(statements, func(statement *ast.Node) bool {
		return ast.IsExpressionStatement(statement) &&
			maintanalysis.SearchNodes(statement, func(node *ast.Node) model.WalkStep {
				if isProcessSignalRegistration(node) || isConditionalBranch(node) {
					return model.WalkStepSkipChildren
				}
				if ast.IsFunctionLike(node) && !runsWithModuleBody(node) {
					return model.WalkStepSkipChildren
				}
				if ast.IsCallExpression(node) && isProcessMember(tsx.Unreparse(node.Expression()), "exit") {
					return model.WalkStepStop
				}
				return model.WalkStepContinue
			})
	})
}

// Shebangs and argument parsing mark a program run from a terminal, where printing is the
// point; DOM globals mark code that runs in a browser.
func hasNonServerBehaviour(hoisted hoistedBindingCache, sourceFile *ast.SourceFile) bool {
	if strings.HasPrefix(sourceFile.Text(), "#!") || exitsFromModuleBody(sourceFile) {
		return true
	}
	found := false
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !found && (isProcessMember(node, "argv") || isBrowserGlobalUse(hoisted, node)) {
			found = true
		}
	})
	return found
}

// A console call directly followed by `process.exit(...)`, or `console.error` followed by `throw`, reports why
// the program is stopping.
func isFailFastReport(node *ast.Node, method string) bool {
	statement := tsx.Parent(node)
	if !ast.IsExpressionStatement(statement) || (!ast.IsBlock(tsx.Parent(statement)) && !ast.IsSourceFile(tsx.Parent(statement))) {
		return false
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	next := slices.Index(siblings, statement) + 1
	if next >= len(siblings) {
		return false
	}
	return isProcessExitStatement(siblings[next]) || (method == "error" && ast.IsThrowStatement(siblings[next]))
}

func messageFor(method string) string {
	stream := "stdout"
	if stderrMethods[method] {
		stream = "stderr"
	}
	return "`console." + method + "` in server code writes unstructured text to the process " + stream + ", with no level, timestamp or request context, so production log tooling cannot filter or route it. Use the project's logger at the matching level, or remove the call if it was debugging output."
}

func valueBindingNames(importClause *ast.Node) []string {
	names := []string{}
	if importClause.Name() != nil {
		names = append(names, importClause.Name().Text())
	}
	namedBindings := importClause.AsImportClause().NamedBindings
	if namedBindings == nil {
		return names
	}
	if ast.IsNamespaceImport(namedBindings) {
		return append(names, namedBindings.Name().Text())
	}
	for _, element := range namedBindings.Elements() {
		if !element.IsTypeOnly() {
			names = append(names, element.Name().Text())
		}
	}
	return names
}

func importedBindingNames(sourceFile *ast.SourceFile) map[string]bool {
	names := map[string]bool{}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		importClause := statement.AsImportDeclaration().ImportClause
		if importClause == nil || importClause.IsTypeOnly() {
			continue
		}
		for _, name := range valueBindingNames(importClause) {
			names[name] = true
		}
	}
	return names
}

func moduleLevelNames(sourceFile *ast.SourceFile, call *ast.Node) map[string]bool {
	names := importedBindingNames(sourceFile)
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if declaration.Initializer() != nil && declaration.End() <= call.Pos() && ast.IsIdentifier(declaration.Name()) {
				names[declaration.Name().Text()] = true
			}
		}
	}
	return names
}

func usesMethodOn(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, objectName string, methods map[string]bool) bool {
	found := false
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !found &&
			ast.IsPropertyAccessExpression(node) &&
			ast.IsIdentifier(tsx.Unreparse(node.Expression())) &&
			tsx.Unreparse(node.Expression()).Text() == objectName &&
			methods[node.Name().Text()] &&
			!hasLocalBinding(hoisted, node, objectName, sourceFile.AsNode()) {
			found = true
		}
	})
	return found
}

// plainLoggerName is "" where the TS returns undefined.
func plainLoggerName(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, call *ast.Node, mappedMethod string) string {
	names := moduleLevelNames(sourceFile, call)
	visible := func(name string) bool {
		return names[name] && !hasLocalBinding(hoisted, call, name, sourceFile.AsNode())
	}
	if visible("logger") {
		return "logger"
	}
	// `log` may be a plain function, so it only counts when the file already calls the same method on it.
	hasLog := visible("log") && usesMethodOn(hoisted, sourceFile, "log", map[string]bool{mappedMethod: true})
	if hasLog {
		return "log"
	}
	return ""
}

func isNestLoggerField(member *ast.Node) bool {
	if !ast.IsPropertyDeclaration(member) || !ast.IsIdentifier(member.Name()) || member.Name().Text() != "logger" ||
		tsx.HasModifier(member, ast.KindStaticKeyword) || member.Initializer() == nil {
		return false
	}
	initializer := member.Initializer()
	return ast.IsNewExpression(initializer) &&
		ast.IsIdentifier(tsx.Unreparse(initializer.Expression())) &&
		tsx.Unreparse(initializer.Expression()).Text() == "Logger"
}

// A method or accessor of an object literal binds `this` to that object, not to a surrounding class.
func isObjectLiteralMember(node *ast.Node) bool {
	return (ast.IsMethodDeclaration(node) || ast.IsGetAccessorDeclaration(node) || ast.IsSetAccessorDeclaration(node)) &&
		ast.IsObjectLiteralExpression(tsx.Parent(node))
}

// `this` only reaches the class from methods and arrow functions, not from nested `function`s, static
// members, static blocks or object-literal methods.
func enclosingNestClassHasLogger(callNode *ast.Node) bool {
	for current := tsx.Parent(callNode); current != nil; current = tsx.Parent(current) {
		if ast.IsFunctionDeclaration(current) || ast.IsFunctionExpression(current) {
			return false
		}
		if ast.IsClassStaticBlockDeclaration(current) {
			return false
		}
		if ast.IsClassElement(current) && tsx.HasModifier(current, ast.KindStaticKeyword) {
			return false
		}
		if isObjectLiteralMember(current) {
			return false
		}
		if ast.IsPropertyDeclaration(current) {
			return slices.ContainsFunc(tsx.Parent(current).Members(), func(member *ast.Node) bool {
				return member.End() <= current.Pos() && isNestLoggerField(member)
			})
		}
		if ast.IsClassLike(current) {
			return slices.ContainsFunc(current.Members(), isNestLoggerField)
		}
	}
	return false
}

// LoggerReplacement is the fix text for one console call.
type LoggerReplacement struct {
	// Replacement is the source text that replaces `console.<method>`.
	Replacement string
}

// ConsoleMethodOf returns the console method a call invokes; ok is false (undefined in TypeScript) otherwise.
func ConsoleMethodOf(node *ast.Node) (method string, ok bool) {
	return consoleMethodOf(hoistedBindingCache{}, node)
}

// LoggerReplacementOf is loggerReplacement; nil when undefined.
//
// The logger call a console call can become, when the file already has a logger in scope. Trace, dir
// and table have no equivalent level, so they never get one.
func LoggerReplacementOf(sourceFile *ast.SourceFile, callNode *ast.Node) *LoggerReplacement {
	hoisted := hoistedBindingCache{}
	method, ok := consoleMethodOf(hoisted, callNode)
	if !ok {
		return nil
	}
	plainMethod := fixableMethods(method)
	if plainMethod == "" {
		return nil
	}
	if enclosingNestClassHasLogger(callNode) {
		return &LoggerReplacement{Replacement: "this.logger." + nestMethods(method)}
	}
	loggerName := plainLoggerName(hoisted, sourceFile, callNode, plainMethod)
	if loggerName == "" {
		return nil
	}
	return &LoggerReplacement{Replacement: loggerName + "." + plainMethod}
}

// Read actual leading comment trivia so a directive embedded in a string cannot hide a console call.
func oxlintConsoleExceptions(sourceFile *ast.SourceFile) map[int]bool {
	lines := map[int]bool{}
	text := sourceFile.Text()
	if !strings.Contains(text, "oxlint-disable-next-line") {
		return lines
	}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !ast.IsStatement(node) && !ast.IsCallExpression(node) && !ast.IsMethodDeclaration(node) {
			return
		}
		for comment := range scanner.GetLeadingCommentRanges(nil, text, node.Pos()) {
			if comment.Kind != ast.KindSingleLineCommentTrivia {
				continue
			}
			body := text[comment.Pos()+2 : comment.End()]
			if separator := oxlintReasonSeparator.Exec(body); separator != nil {
				body = body[:separator.Index]
			}
			match := oxlintDisableNextLine.Exec(body)
			if match == nil {
				continue
			}
			rules, _ := match.Group(1)
			if slices.Contains(oxlintRuleListSeparator.Split(rules), "no-console") {
				lines[tsx.ECMALine(sourceFile, comment.Pos())+2] = true
			}
		}
	})
	return lines
}

// `console.log()` prints an empty line, which carries nothing a logger would record. `trace`, `dir` and `table`
// have no logger level and are left as they are.
func isBlankLine(node *ast.Node, method string) bool {
	return fixableMethods(method) != "" && len(tsx.Arguments(node)) == 0
}

func isReportable(hoisted hoistedBindingCache, node *ast.Node, sourceFile *ast.SourceFile, method string) bool {
	return !isBlankLine(node, method) &&
		!isInDevGuard(hoisted, node, sourceFile) &&
		!isInsideLoggerImplementationOrBoundary(node) &&
		!isInsideLogWrapper(node) &&
		!(method == "error" && (isLastResortReport(node, sourceFile) || isCentralErrorHandler(node))) &&
		!isFailFastReport(node, method)
}

// ConsolePolicy is what decides which console calls count. AllowedMethods is nil for the default empty list;
// ScanResolver is nil when undefined.
type ConsolePolicy struct {
	Options        *core.CompilerOptions
	AllowedMethods []string
	ScanResolver   model.SpecifierResolver
}

// CheckStrayConsole reports console calls in production code. It reads the file system (test-path probes, package files), so it takes the
// leading fileSystem parameter.
func CheckStrayConsole(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string, policy ConsolePolicy) []*rule.Finding {
	if !strings.Contains(sourceFile.Text(), "console.") {
		return []*rule.Finding{}
	}
	normalized := system.NormalizeSlashes(file)
	if sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), func(string) string { return file }) != sharedmisc.TestPathNone ||
		nonProductionPath.Test(normalized) ||
		frontendPath.Test(normalized) ||
		maintanalysis.IsVendoredOrSamplePath(normalized) ||
		sharedmisc.IsVendoredMinified(file) ||
		analysis.GeneratedSource(sourceFile, file) {
		return []*rule.Finding{}
	}
	if maintanalysis.IsBundledLibrary(sourceFile) {
		return []*rule.Finding{}
	}
	if !isServerCode(fileSystem, sourceFile, policy.Options) || definesLogger(sourceFile, file) {
		return []*rule.Finding{}
	}
	hoisted := hoistedBindingCache{}
	if hasNonServerBehaviour(hoisted, sourceFile) {
		return []*rule.Finding{}
	}
	isDisabled := maintanalysis.EslintDisabledLines(sourceFile, maintanalysis.NO_CONSOLE_RULES, false)
	oxlintExceptions := oxlintConsoleExceptions(sourceFile)
	isTooling := architecture.ToolingConsoleContext(fileSystem, sourceFile)
	lacksLogger := sync.OnceValue(func() bool {
		return !importsLogger(sourceFile) && lacksProjectLogger(fileSystem, sourceFile.FileName())
	})
	findings := []*rule.Finding{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		method, ok := consoleMethodOf(hoisted, node)
		if !ok || slices.Contains(policy.AllowedMethods, method) || !isReportable(hoisted, node, sourceFile, method) {
			return
		}
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
		if isDisabled(line+1) || oxlintExceptions[line+1] || isTooling(node) {
			return
		}
		finding := rule.NewFinding(file, line+1, character+1, "stray-console", messageFor(method))
		if problemReportMethods[method] && LoggerReplacementOf(sourceFile, node) == nil && lacksLogger() {
			finding.Set("contextualReason", noLoggerReason)
		}
		findings = append(findings, finding)
	})
	if len(findings) > 0 && architecture.IsCliOnlyReachableHelper(fileSystem, sourceFile, file, policy.ScanResolver) {
		return []*rule.Finding{}
	}
	return findings
}
