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
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// consoleMethods is CONSOLE_METHODS: strayConsoleMethods of lib/shared/reporting/stray-console-methods.ts, which stays
// in Node.
var consoleMethods = map[string]bool{"log": true, "info": true, "debug": true, "warn": true, "error": true, "trace": true, "dir": true, "table": true}

// Output of these methods goes to stderr; the rest goes to stdout.
var stderrMethods = map[string]bool{"warn": true, "error": true, "trace": true}

var (
	testModulePath   = jsre.MustCompile(`(?:(?:^|/)tests?|\.integ)\.[cm]?[jt]sx?$`, "i")
	testExamplePath  = jsre.MustCompile(`(?:^|/)[\w-]+-tests/(?:[^/]+/)*[\w-]+[-_]examples?/`, "i")
	portBanner       = jsre.MustCompile(`\b(?:server|listening)\b.*\bport\s*:?\s*$`, "i")
	migrationMessage = jsre.MustCompile(`\bmigrat(?:e|ing|ions?)\b`, "i")
	// Files that are run once by hand or by a tool, where printing is the point. Matched against the
	// project-relative path the scan reports, so directories above the project root never count.
	nonProductionPath = jsre.MustCompile(`(?:^|\/)(?:seeds?|seeders?|migrations?|scripts?|bin|cli|commands?|tools?|dev-?env|bench|benchmarks?|examples?(?:[-_](?:apps?|projects?))?|playground|stories)\/|(?:^|\/)(?:[\w.-]*[.-])?(?:migrations?|migrate)\.[cm]?[jt]s$|(?:^|\/)(?:[\w.]+-)?migrations?-(?:runner|scripts?)\/|(?:^|\/)benchmarks?\.[cm]?[jt]sx?$|\.stories\.[cm]?[jt]sx?$|\.config\.[cm]?[jt]sx?$|\.d\.[cm]?ts$`, "i")
	// Frontend folders hold code that runs in a browser, which this rule leaves alone.
	frontendPath             = jsre.MustCompile(`(?:^|\/)(?:client|frontend|web|browser|public|static|ui|components|views|hooks|composables)\/`, "i")
	loggerFileName           = jsre.MustCompile(`^(?:logger|log|logging|[\w-]*[.-]logger)$`, "i")
	loggerImplementationName = jsre.MustCompile(`^(?:log|logger|createLogger|makeLogger|getLogger|\w*Logger)$`, "i")
	logWrapperName           = jsre.MustCompile(`^(?:log(?:[A-Z_]\w*)?|(?:debug|dbg|verbose|trace)Log)$`, "")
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
	// A TypeScript alias or namespace can supply a different process.env. Keep diagnostics
	// visible when the runtime binding is uncertain.
	if target == "process" && (ast.IsImportEqualsDeclaration(statement) || ast.IsModuleDeclaration(statement) || ast.IsEnumDeclaration(statement)) {
		return ast.IsIdentifier(statement.Name()) && statement.Name().Text() == target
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
	if !ast.IsCallExpression(node) {
		return "", false
	}
	access, known := coresyntaxast.MemberAccess(sharedmisc.UnwrapExpression(node.Expression()))
	if !known || !consoleMethods[access.Name] {
		return "", false
	}
	receiver := sharedmisc.UnwrapExpression(access.Receiver)
	if !ast.IsIdentifier(receiver) || receiver.Text() != "console" || hasLocalBinding(hoisted, node, "console", nil) {
		return "", false
	}
	return access.Name, true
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
	if devWhenFalse.Test(text) || isElectronPackagedCheck(hoisted, expression, sourceFile) {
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

// DEBUG can also be enabled in production. Keep the diagnostic in --all-findings.
const debugConsoleReason = "This console call runs only when process.env.DEBUG explicitly enables diagnostics."

func explicitDebugSwitch(hoisted hoistedBindingCache, node *ast.Node) bool {
	if !ast.IsBinaryExpression(node) {
		return false
	}
	comparison := node.AsBinaryExpression()
	if comparison.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || !ast.IsStringLiteral(comparison.Right) {
		return false
	}
	flag := comparison.Left
	return (comparison.Right.Text() == "true" || comparison.Right.Text() == "1") &&
		ast.IsPropertyAccessExpression(flag) && flag.Name().Text() == "DEBUG" &&
		isProcessMember(flag.Expression(), "env") && !hasLocalBinding(hoisted, flag, "process", nil)
}

// Include writes in closures and redeclarations of a function-scoped var.
func hasOtherWrites(scope, name *ast.Node) bool {
	return maintanalysis.SearchNodes(scope, func(node *ast.Node) model.WalkStep {
		if node != name && ast.IsIdentifier(node) && node.Text() == name.Text() && ast.IsWriteAccessForReference(node) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
}

// Limit aliases to a preceding declaration in the same function body or module.
func debugSwitchAlias(hoisted hoistedBindingCache, aliases map[*ast.Node]bool, scope, identifier *ast.Node) bool {
	if !ast.IsSourceFile(scope) && !(ast.IsBlock(scope) && ast.IsFunctionLike(scope.Parent)) {
		return false
	}
	for _, statement := range tsx.Statements(scope) {
		if statement.End() > identifier.Pos() || !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			name := declaration.Name()
			if !ast.IsIdentifier(name) || name.Text() != identifier.Text() || declaration.Initializer() == nil {
				continue
			}
			// Shared guards should scan the scope for writes only once per declaration.
			if stable, known := aliases[declaration]; known {
				return stable
			}
			if explicitDebugSwitch(hoisted, unwrapParentheses(declaration.Initializer())) {
				aliases[declaration] = !hasOtherWrites(scope, name)
				return aliases[declaration]
			}
		}
	}
	return false
}

func isDebugConsole(hoisted hoistedBindingCache, aliases map[*ast.Node]bool, node *ast.Node) bool {
	for child, parent := node, node.Parent; parent != nil && !ast.IsFunctionLike(parent); child, parent = parent, parent.Parent {
		if !ast.IsIfStatement(parent) || parent.AsIfStatement().ThenStatement != child {
			continue
		}
		condition := unwrapParentheses(parent.Expression())
		if explicitDebugSwitch(hoisted, condition) || (ast.IsIdentifier(condition) && debugSwitchAlias(hoisted, aliases, parent.Parent, condition)) {
			return true
		}
	}
	return false
}

// A dedicated <topic>_log wrapper forwards its parameters only when the
// corresponding logging switch is on. Keep other logging in its body visible.
func switchedLogWrapper(node *ast.Node) bool {
	wrapper := tsx.FindAncestor(node, ast.IsFunctionLike)
	if wrapper == nil || !ast.IsFunctionDeclaration(wrapper) || wrapper.Name() == nil {
		return false
	}
	topic, matched := strings.CutSuffix(wrapper.Name().Text(), "_log")
	if !matched || topic == "" || len(tsx.Arguments(node)) == 0 {
		return false
	}
	for _, argument := range tsx.Arguments(node) {
		if !ast.IsIdentifier(argument) || !hasParameterNamed(wrapper, argument.Text()) {
			return false
		}
	}
	for child, parent := node, node.Parent; parent != wrapper; child, parent = parent, parent.Parent {
		if ast.IsIfStatement(parent) && parent.AsIfStatement().ThenStatement == child &&
			ast.IsIdentifier(parent.Expression()) && parent.Expression().Text() == "log_"+topic+"_enabled" {
			return true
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
	if exportsSomething(sourceFile) {
		return false
	}
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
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
	text := sourceFile.Text()
	// Escaped identifiers can spell process, argv, exit or browser globals
	// without their literal text. In that case keep both syntax checks.
	escaped := strings.Contains(text, `\u`)
	process := escaped || strings.Contains(text, "process")
	if strings.HasPrefix(text, "#!") || (process && (escaped || strings.Contains(text, "exit")) && exitsFromModuleBody(sourceFile)) {
		return true
	}
	if !escaped && !(process && strings.Contains(text, "argv")) && !strings.Contains(text, "window") && !strings.Contains(text, "document") {
		return false
	}
	found := false
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !found && (isProcessMember(node, "argv") || isBrowserGlobalUse(hoisted, node)) {
			found = true
		}
	})
	return found
}

func nextConsoleStatement(node *ast.Node) *ast.Node {
	statement := tsx.Parent(node)
	if !ast.IsExpressionStatement(statement) || (!ast.IsBlock(tsx.Parent(statement)) && !ast.IsSourceFile(tsx.Parent(statement))) {
		return nil
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	next := slices.Index(siblings, statement) + 1
	if next <= 0 || next >= len(siblings) {
		return nil
	}
	return siblings[next]
}

// A repeated poll announces a transition only after checking and updating its previous state.
func announcesStateChange(node *ast.Node) bool {
	args := tsx.Arguments(node)
	if len(args) != 1 || !ast.IsConditionalExpression(args[0]) || !ast.IsExpressionStatement(node.Parent) || !ast.IsBlock(node.Parent.Parent) {
		return false
	}
	message := args[0].AsConditionalExpression()
	if !ast.IsIdentifier(message.Condition) || !ast.IsStringLiteralLike(message.WhenTrue) || !ast.IsStringLiteralLike(message.WhenFalse) {
		return false
	}
	first, second := message.WhenTrue.Text(), message.WhenFalse.Text()
	tag, _, tagged := strings.Cut(first, "] ")
	if !tagged || len(tag) < 2 || tag[0] != '[' || first == second || !strings.HasPrefix(second, tag+"] ") ||
		!addsWords(message.WhenTrue) || !addsWords(message.WhenFalse) {
		return false
	}
	statements := tsx.Statements(node.Parent.Parent)
	index := slices.Index(statements, node.Parent)
	if index < 2 || !ast.IsIfStatement(statements[index-2]) || !ast.IsExpressionStatement(statements[index-1]) {
		return false
	}
	guard := statements[index-2].AsIfStatement()
	update := statements[index-1].Expression()
	if guard.ElseStatement != nil || !ast.IsReturnStatement(guard.ThenStatement) || guard.ThenStatement.Expression() != nil ||
		!ast.IsBinaryExpression(guard.Expression) || !ast.IsBinaryExpression(update) {
		return false
	}
	compare, assign := guard.Expression.AsBinaryExpression(), update.AsBinaryExpression()
	if compare.OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken || assign.OperatorToken.Kind != ast.KindEqualsToken ||
		!ast.IsIdentifier(compare.Left) || !ast.IsIdentifier(compare.Right) || !ast.IsIdentifier(assign.Left) || !ast.IsIdentifier(assign.Right) {
		return false
	}
	previous, current := assign.Left.Text(), assign.Right.Text()
	return previous != current && current == message.Condition.Text() &&
		((compare.Left.Text() == previous && compare.Right.Text() == current) ||
			(compare.Left.Text() == current && compare.Right.Text() == previous))
}

func isMigrationProgress(node, next *ast.Node) bool {
	args := tsx.Arguments(node)
	if len(args) != 1 || !ast.IsStringLiteralLike(args[0]) || !migrationMessage.Test(args[0].Text()) ||
		next == nil || !ast.IsExpressionStatement(next) || !ast.IsAwaitExpression(next.Expression()) {
		return false
	}
	call := next.Expression().Expression()
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return false
	}
	method := call.Expression()
	group := method.Expression()
	return ast.IsPropertyAccessExpression(group) && group.Name().Text() == "migrate" &&
		(method.Name().Text() == "latest" || method.Name().Text() == "rollback")
}

func isConsoleSpacer(hoisted hoistedBindingCache, node, next *ast.Node) bool {
	args := tsx.Arguments(node)
	if len(args) != 1 || !ast.IsStringLiteralLike(args[0]) || args[0].Text() != "" ||
		next == nil || !ast.IsExpressionStatement(next) {
		return false
	}
	method, ok := consoleMethodOf(hoisted, next.Expression())
	return ok && method == "log"
}

// A module can announce startup with a timestamp. Keep dynamic payloads
// and function bodies (including request callbacks) visible by default.
func timestampedStartupInfo(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, node *ast.Node) bool {
	args := tsx.Arguments(node)
	if len(args) != 1 || !ast.IsTemplateExpression(args[0]) || tsx.FindAncestor(node, ast.IsFunctionLike) != nil {
		return false
	}
	template := args[0].AsTemplateExpression()
	if template.Head.Text() != "[" || len(template.TemplateSpans.Nodes) != 1 {
		return false
	}
	span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
	return strings.HasPrefix(span.Literal.Text(), "] ") && word.Test(span.Literal.Text()) &&
		tsx.Text(sourceFile, span.Expression) == "new Date().toISOString()" &&
		!hasLocalBinding(hoisted, node, "Date", nil)
}

func electronSwitchLog(hoisted hoistedBindingCache, source *ast.SourceFile, node, next *ast.Node) bool {
	if next == nil || !ast.IsExpressionStatement(next) || !ast.IsCallExpression(next.Expression()) {
		return false
	}
	call := next.Expression()
	args := tsx.Arguments(call)
	if len(args) != 2 || !ast.IsIdentifier(args[1]) || !ast.IsPropertyAccessExpression(call.Expression()) ||
		call.Expression().Name().Text() != "appendSwitch" || tsx.FindAncestor(node, ast.IsFunctionLike) != nil {
		return false
	}
	group := call.Expression().Expression()
	if !ast.IsPropertyAccessExpression(group) || group.Name().Text() != "commandLine" || !ast.IsIdentifier(group.Expression()) {
		return false
	}
	value := args[1].Text()
	reportsValue := slices.ContainsFunc(tsx.Arguments(node), func(argument *ast.Node) bool {
		return ast.IsTemplateExpression(argument) && slices.ContainsFunc(argument.AsTemplateExpression().TemplateSpans.Nodes, func(span *ast.Node) bool {
			expression := span.AsTemplateSpan().Expression
			return ast.IsIdentifier(expression) && expression.Text() == value
		})
	})
	app := group.Expression().Text()
	if !reportsValue || hasLocalBinding(hoisted, node, app, source.AsNode()) {
		return false
	}
	return namedConsoleImport(source, "electron", "app", app)
}

func namedConsoleImport(source *ast.SourceFile, module, name, local string) bool {
	for _, statement := range tsx.Statements(source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) ||
			statement.ModuleSpecifier().Text() != module || statement.ImportClause() == nil || statement.ImportClause().IsTypeOnly() {
			continue
		}
		names := statement.ImportClause().AsImportClause().NamedBindings
		if names != nil && ast.IsNamedImports(names) && slices.ContainsFunc(names.Elements(), func(imported *ast.Node) bool {
			return !imported.IsTypeOnly() && imported.PropertyNameOrName().Text() == name && imported.Name().Text() == local
		}) {
			return true
		}
	}
	return false
}

func callsProperty(node *ast.Node, name string) bool {
	return ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == name
}

// A table separator joins runs of punctuation, without printing row data.
func isTableDivider(node *ast.Node) bool {
	args := tsx.Arguments(node)
	if len(args) != 1 || !callsProperty(args[0], "join") {
		return false
	}
	gap := tsx.Arguments(args[0])
	mapped := args[0].Expression().Expression()
	if len(gap) != 1 || !ast.IsStringLiteralLike(gap[0]) || strings.TrimSpace(gap[0].Text()) != "" ||
		!callsProperty(mapped, "map") {
		return false
	}
	callback := tsx.Arguments(mapped)
	if len(callback) != 1 || !ast.IsArrowFunction(callback[0]) {
		return false
	}
	body := callback[0].Body()
	if !callsProperty(body, "repeat") {
		return false
	}
	mark := body.Expression().Expression()
	owner := tsx.FindAncestor(node, ast.IsFunctionLike)
	return ast.IsStringLiteralLike(mark) && (mark.Text() == "-" || mark.Text() == "=") &&
		owner != nil && ast.IsFunctionDeclaration(owner) && owner.Name() != nil &&
		(owner.Name().Text() == "table" || strings.HasSuffix(owner.Name().Text(), "Table"))
}

func announcesServerPort(source *ast.SourceFile, node, next *ast.Node) bool {
	args := tsx.Arguments(node)
	if len(args) != 1 || !ast.IsTemplateExpression(args[0]) || next == nil || !ast.IsSourceFile(next.Parent) ||
		!ast.IsExpressionStatement(next) || !ast.IsCallExpression(next.Expression()) {
		return false
	}
	template := args[0].AsTemplateExpression()
	if len(template.TemplateSpans.Nodes) != 1 || !portBanner.Test(template.Head.Text()) {
		return false
	}
	span := template.TemplateSpans.Nodes[0].AsTemplateSpan()
	call := next.Expression()
	options := tsx.Arguments(call)
	if !ast.IsIdentifier(span.Expression) || word.Test(span.Literal.Text()) || !ast.IsIdentifier(call.Expression()) ||
		len(options) != 1 || !ast.IsObjectLiteralExpression(options[0]) {
		return false
	}
	matchesPort := false
	for _, property := range options[0].Properties() {
		if ast.IsSpreadAssignment(property) || property.Name() == nil || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		if property.Name().Text() == "port" {
			matchesPort = ast.IsShorthandPropertyAssignment(property) && span.Expression.Text() == "port" ||
				ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Initializer()) && property.Initializer().Text() == span.Expression.Text()
		}
	}
	return matchesPort && !importsLogger(source) && namedConsoleImport(source, "@hono/node-server", "serve", call.Expression().Text())
}

func electronDesktopPackage(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) bool {
	if !strings.Contains("/"+file, "/desktop/") {
		return false
	}
	dir := tspath.GetDirectoryPath(system.NormalizeSlashes(sourceFile.FileName()))
	return remembered(fileSystem, "electron-desktop", dir, func(fs vfs.FS, directory string) bool {
		root, found := frontendlifecycle.NearestPackageRoot(fs, directory)
		if !found || tspath.GetBaseFileName(root) != "desktop" {
			return false
		}
		dependencies := frontendlifecycle.ManifestDependencies(fs, root)
		return dependencies.Has("electron") && !dependencies.Has("express") && !dependencies.Has("fastify") &&
			!dependencies.Has("koa") && !dependencies.Has("hono") && !dependencies.Has("@nestjs/core")
	})
}

func playwrightReporterName(sourceFile *ast.SourceFile) string {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) ||
			statement.ModuleSpecifier().Text() != "@playwright/test/reporter" || statement.ImportClause() == nil {
			continue
		}
		names := statement.ImportClause().AsImportClause().NamedBindings
		if names == nil || !ast.IsNamedImports(names) {
			continue
		}
		for _, imported := range names.Elements() {
			if imported.PropertyNameOrName().Text() == "Reporter" {
				return imported.Name().Text()
			}
		}
	}
	return ""
}

func playwrightReportOutput(sourceFile *ast.SourceFile, method *ast.Node) bool {
	if !ast.IsIdentifier(method.Name()) || method.Name().Text() != "onEnd" {
		return false
	}
	clauses := method.Parent.ClassLikeData().HeritageClauses
	if clauses == nil {
		return false
	}
	reporter := playwrightReporterName(sourceFile)
	if reporter == "" {
		return false
	}
	for _, clause := range clauses.Nodes {
		heritage := clause.AsHeritageClause()
		if heritage.Token == ast.KindImplementsKeyword && slices.ContainsFunc(heritage.Types.Nodes, func(base *ast.Node) bool {
			return ast.IsIdentifier(base.Expression()) && base.Expression().Text() == reporter
		}) {
			return true
		}
	}
	return false
}

// Terminal progress renderers finish a line before printing the summary.
// Require both adjacent branches to share the same switch.
func isTerminalSummary(hoisted hoistedBindingCache, node *ast.Node) bool {
	body := node.Parent
	if !ast.IsExpressionStatement(body) {
		return false
	}
	if ast.IsBlock(body.Parent) {
		body = body.Parent
		if len(tsx.Statements(body)) != 1 {
			return false
		}
	}
	guard := body.Parent
	if !ast.IsIfStatement(guard) || guard.AsIfStatement().ThenStatement != body ||
		!(ast.IsBlock(guard.Parent) || ast.IsSourceFile(guard.Parent)) || !ast.IsPropertyAccessExpression(guard.Expression()) {
		return false
	}
	statements := tsx.Statements(guard.Parent)
	index := slices.Index(statements, guard)
	if index <= 0 || !ast.IsIfStatement(statements[index-1]) {
		return false
	}
	previous := statements[index-1].AsIfStatement()
	if previous.ElseStatement != nil || !ast.IsBinaryExpression(previous.Expression) ||
		previous.Expression.AsBinaryExpression().OperatorToken.Kind != ast.KindAmpersandAmpersandToken {
		return false
	}
	left := previous.Expression.AsBinaryExpression().Left
	flag := guard.Expression()
	if !ast.IsPropertyAccessExpression(left) || left.Name().Text() != flag.Name().Text() ||
		!ast.IsIdentifier(left.Expression()) || !ast.IsIdentifier(flag.Expression()) || left.Expression().Text() != flag.Expression().Text() {
		return false
	}
	write := previous.ThenStatement
	if ast.IsBlock(write) && len(tsx.Statements(write)) == 1 {
		write = tsx.Statements(write)[0]
	}
	if !ast.IsExpressionStatement(write) || !ast.IsCallExpression(write.Expression()) {
		return false
	}
	method, args := write.Expression().Expression(), tsx.Arguments(write.Expression())
	return ast.IsPropertyAccessExpression(method) && method.Name().Text() == "write" && isProcessMember(method.Expression(), "stdout") &&
		!hasLocalBinding(hoisted, method, "process", nil) && len(args) == 1 && ast.IsStringLiteralLike(args[0]) && args[0].Text() == "\n"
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

type loggerBindingCache struct {
	visibleFrom map[string]int
	logMethods  map[string]bool
}

func loggerBindings(sourceFile *ast.SourceFile) map[string]int {
	names := map[string]int{}
	for name := range importedBindingNames(sourceFile) {
		names[name] = 0
	}
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if declaration.Initializer() == nil || !ast.IsIdentifier(declaration.Name()) {
				continue
			}
			name := declaration.Name().Text()
			if _, known := names[name]; !known {
				names[name] = declaration.End()
			}
		}
	}
	return names
}

func (bindings *loggerBindingCache) usesLogMethod(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, method string) bool {
	if used, known := bindings.logMethods[method]; known {
		return used
	}
	used := maintanalysis.SearchNodes(sourceFile.AsNode(), func(node *ast.Node) model.WalkStep {
		if ast.IsPropertyAccessExpression(node) &&
			ast.IsIdentifier(tsx.Unreparse(node.Expression())) &&
			tsx.Unreparse(node.Expression()).Text() == "log" &&
			node.Name().Text() == method &&
			!hasLocalBinding(hoisted, node, "log", sourceFile.AsNode()) {
			return model.WalkStepStop
		}
		return model.WalkStepContinue
	})
	if bindings.logMethods == nil {
		bindings.logMethods = map[string]bool{}
	}
	bindings.logMethods[method] = used
	return used
}

// plainLoggerName is "" where the TS returns undefined.
func (bindings *loggerBindingCache) plainLoggerName(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, call *ast.Node, mappedMethod string) string {
	if bindings.visibleFrom == nil {
		bindings.visibleFrom = loggerBindings(sourceFile)
	}
	visible := func(name string) bool {
		start, known := bindings.visibleFrom[name]
		return known && start <= call.Pos() && !hasLocalBinding(hoisted, call, name, sourceFile.AsNode())
	}
	if visible("logger") {
		return "logger"
	}
	// `log` may be a plain function, so it only counts when the file already calls the same method on it.
	if visible("log") && bindings.usesLogMethod(hoisted, sourceFile, mappedMethod) {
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
	var bindings loggerBindingCache
	return bindings.replacementForConsoleMethod(hoisted, sourceFile, callNode, method)
}

func (bindings *loggerBindingCache) replacementForConsoleMethod(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, callNode *ast.Node, method string) *LoggerReplacement {
	plainMethod := fixableMethods(method)
	if plainMethod == "" {
		return nil
	}
	if enclosingNestClassHasLogger(callNode) {
		return &LoggerReplacement{Replacement: "this.logger." + nestMethods(method)}
	}
	loggerName := bindings.plainLoggerName(hoisted, sourceFile, callNode, plainMethod)
	if loggerName == "" {
		return nil
	}
	return &LoggerReplacement{Replacement: loggerName + "." + plainMethod}
}

// Read actual leading comment trivia so a directive embedded in a string cannot hide a console call.
func oxlintConsoleExceptions(sourceFile *ast.SourceFile, lines map[int]bool) func(*ast.Node) {
	text := sourceFile.Text()
	lastDirective := strings.LastIndex(text, "oxlint-disable-next-line")
	if lastDirective == -1 {
		return nil
	}
	lastPosition := -1
	return func(node *ast.Node) {
		if node.Pos() > lastDirective || node.Pos() == lastPosition ||
			(!ast.IsStatement(node) && !ast.IsCallExpression(node) && !ast.IsMethodDeclaration(node)) {
			return
		}
		lastPosition = node.Pos()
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
	}
}

// `console.log()` prints an empty line, which carries nothing a logger would record. `trace`, `dir` and `table`
// have no logger level and are left as they are.
func isBlankLine(node *ast.Node, method string) bool {
	return fixableMethods(method) != "" && len(tsx.Arguments(node)) == 0
}

func isReportable(hoisted hoistedBindingCache, levelLoggers levelLoggerCache, node *ast.Node, sourceFile *ast.SourceFile, method string) bool {
	return !isBlankLine(node, method) &&
		!isInDevGuard(hoisted, node, sourceFile) &&
		!isInsideLoggerImplementationOrBoundary(node) &&
		!isInsideLogWrapper(node) &&
		!isLevelLoggerOutput(hoisted, levelLoggers, node) &&
		!(method == "error" && (isLastResortReport(node, sourceFile) || isCentralErrorHandler(node)))
}

const testServerReason = "This test server configures a test environment or coverage provider. Its output may belong to the test runner."
const testRunnerReason = "This test helper imports a test runner and may print assertion diagnostics."

func nodeTestCallback(hoisted hoistedBindingCache, source *ast.SourceFile, owner *ast.Node) bool {
	if !ast.IsCallExpression(owner.Parent) || !ast.IsIdentifier(owner.Parent.Expression()) {
		return false
	}
	callee := owner.Parent.Expression()
	name := callee.Text()
	return (name == "it" || name == "test") && namedConsoleImport(source, "node:test", name, name) &&
		!hasLocalBinding(hoisted, callee, name, source.AsNode())
}

func setsTestEnvironment(hoisted hoistedBindingCache, statement *ast.Node) bool {
	if !ast.IsExpressionStatement(statement) || !ast.IsBinaryExpression(statement.Expression()) {
		return false
	}
	assignment := statement.Expression().AsBinaryExpression()
	target := assignment.Left
	return assignment.OperatorToken.Kind == ast.KindEqualsToken && ast.IsStringLiteral(assignment.Right) && assignment.Right.Text() == "test" &&
		ast.IsPropertyAccessExpression(target) && target.Name().Text() == "NODE_ENV" && isProcessMember(target.Expression(), "env") &&
		!hasLocalBinding(hoisted, target, "process", nil)
}

// A server can have a tests endpoint or a tooling service. Require runtime
// evidence too before treating output as non-server.
func consoleUtilityReason(hoisted hoistedBindingCache, sourceFile *ast.SourceFile, file string) string {
	isTest := testModulePath.Test(file)
	isExample := strings.Contains(file, "-tests/") && testExamplePath.Test(file)
	isTestServer := strings.Contains("/"+file, "/test-server/")
	isTool := strings.Contains("/"+file, "/tooling/")
	if !isTest && !isTool && !isTestServer && !isExample {
		return ""
	}
	parser := false
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if isTestServer && setsTestEnvironment(hoisted, statement) {
			return testServerReason
		}
		if isTool && (ast.IsExportDeclaration(statement) || ast.IsExportAssignment(statement) ||
			(tsx.HasModifier(statement, ast.KindExportKeyword) && !ast.IsInterfaceDeclaration(statement) && !ast.IsTypeAliasDeclaration(statement))) {
			isTool = false
		}
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) {
			continue
		}
		clause := statement.ImportClause()
		if clause == nil || clause.IsTypeOnly() || len(valueBindingNames(clause)) == 0 {
			continue
		}
		module := statement.ModuleSpecifier().Text()
		if isTestServer && strings.HasPrefix(module, "@vitest/coverage-") {
			return testServerReason
		}
		switch module {
		case "node:assert", "node:assert/strict":
			if isExample {
				return "This example inside a test suite imports Node assertions and may print diagnostics."
			}
		case "vitest", "node:test", "@jest/globals", "mocha":
			if isTest {
				return testRunnerReason
			}
		case "arg", "commander", "minimist", "yargs":
			parser = true
		}
	}
	if parser && isTool {
		return "This tooling script imports a command-line parser and may print progress for the operator."
	}
	return ""
}

// ConsolePolicy is what decides which console calls count. AllowedMethods is nil for the default empty list;
// ScanResolver is nil when undefined.
type ConsolePolicy struct {
	Options        *core.CompilerOptions
	AllowedMethods []string
	ScanResolver   model.SpecifierResolver
	// LoggerFiles is nil for a caller without an inventory.
	LoggerFiles *model.LoggerFiles
}

// CheckStrayConsole reports console calls in production code. It reads the file system (test-path probes, package files), so it takes the
// leading fileSystem parameter.
func CheckStrayConsole(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string, policy ConsolePolicy) []*rule.Finding {
	if !strings.Contains(sourceFile.Text(), "console") {
		return []*rule.Finding{}
	}
	normalized := system.NormalizeSlashes(file)
	if sharedmisc.TestPathKindInProject(fileSystem, sourceFile.FileName(), func(string) string { return file }) != sharedmisc.TestPathNone ||
		nonProductionPath.Test(normalized) ||
		isElectronBuilderConfig(fileSystem, sourceFile) ||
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
	if hasNonServerBehaviour(hoisted, sourceFile) || isElectronBuilderHook(fileSystem, sourceFile) {
		return []*rule.Finding{}
	}
	isDisabled := maintanalysis.EslintDisabledLines(sourceFile, maintanalysis.NO_CONSOLE_RULES, true)
	oxlintExceptions := map[int]bool{}
	collectOxlint := oxlintConsoleExceptions(sourceFile, oxlintExceptions)
	isTooling := architecture.ToolingConsoleContext(fileSystem, sourceFile)
	utilityReason := consoleUtilityReason(hoisted, sourceFile, normalized)
	desktop := sync.OnceValue(func() bool { return electronDesktopPackage(fileSystem, sourceFile, normalized) })
	hasDebugFlag := strings.Contains(sourceFile.Text(), "DEBUG")
	hasNodeEnv := strings.Contains(sourceFile.Text(), "NODE_ENV")
	debugAliases := map[*ast.Node]bool{}
	levelLoggers := levelLoggerCache{}
	switches := consoleSwitchCache{}
	var bindings loggerBindingCache
	fileReason := sync.OnceValue(func() string { return fileContextReason(fileSystem, sourceFile, normalized) })
	hasLoggerImport := sync.OnceValue(func() bool { return importsLogger(sourceFile) })
	lacksLogger := sync.OnceValue(func() bool { return lacksProjectLogger(fileSystem, sourceFile.FileName(), policy.LoggerFiles) })
	findings := []*rule.Finding{}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if collectOxlint != nil {
			collectOxlint(node)
		}
		method, ok := consoleMethodOf(hoisted, node)
		if !ok || slices.Contains(policy.AllowedMethods, method) {
			return
		}
		// A console call before process.exit or console.error before throw reports why the program is stopping.
		next := nextConsoleStatement(node)
		if next != nil && (isProcessExitStatement(next) || (method == "error" && ast.IsThrowStatement(next))) {
			return
		}
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
		if isDisabled(line+1) || oxlintExceptions[line+1] || isTooling(node) ||
			!isReportable(hoisted, levelLoggers, node, sourceFile, method) {
			return
		}
		finding := rule.NewFinding(file, line+1, character+1, "stray-console", messageFor(method))
		if utilityReason == testServerReason {
			finding.Set("contextualReason", utilityReason)
		} else if reason := fileReason(); reason != "" {
			finding.Set("contextualReason", reason)
		} else if isColouredOutput(hoisted, sourceFile, node, method) && !hasLoggerImport() && lacksLogger() {
			finding.Set("contextualReason", colouredOutputReason)
		} else if relaysChildOutput(node) {
			finding.Set("contextualReason", childOutputReason)
		} else if printsJSONRecord(hoisted, node) {
			finding.Set("contextualReason", jsonRecordReason)
		} else if isLoggerFallback(sourceFile, node) {
			finding.Set("contextualReason", loggerFallbackReason)
		} else if (method == "log" || method == "info") && (isListenBanner(node) || announcesAddress(node)) {
			finding.Set("contextualReason", listenBannerReason)
		} else if method == "info" && timestampedStartupInfo(hoisted, sourceFile, node) && !hasLoggerImport() {
			finding.Set("contextualReason", "This module prints a timestamped status message during startup.")
		} else if method == "log" && isConsoleSpacer(hoisted, node, next) {
			finding.Set("contextualReason", "This empty line separates console output.")
		} else if method == "log" && isTerminalSummary(hoisted, node) {
			finding.Set("contextualReason", "The same switch controls this message and a preceding terminal newline.")
		} else if hasDebugFlag && isDebugConsole(hoisted, debugAliases, node) {
			finding.Set("contextualReason", debugConsoleReason)
		} else if hasNodeEnv && returnsInProduction(hoisted, node) {
			finding.Set("contextualReason", "This function returns before this console call when process.env.NODE_ENV is production.")
		} else if reason := switches.switchedOutputReason(node); reason != "" {
			finding.Set("contextualReason", reason)
		} else if method == "log" && switchedLogWrapper(node) {
			finding.Set("contextualReason", "This logging wrapper forwards its parameters under a matching logging switch.")
		} else if method == "log" && announcesServerPort(sourceFile, node, next) {
			finding.Set("contextualReason", "This startup banner announces the port passed to the following server call.")
		} else if method == "log" && isTableDivider(node) {
			finding.Set("contextualReason", "This table formatter prints a separator aligned to the column widths.")
		} else if method == "log" && electronSwitchLog(hoisted, sourceFile, node, next) {
			finding.Set("contextualReason", "This startup message reports a command-line switch value immediately before Electron applies it.")
		} else if (method == "log" || method == "info") && announcesStateChange(node) {
			finding.Set("contextualReason", "This tagged status message reports a state change only when the value changes.")
		} else if (method == "log" || method == "info") && isMigrationProgress(node, next) {
			finding.Set("contextualReason", "This static message announces a database migration immediately before the awaited migration call.")
		} else if utilityReason != "" && (method == "log" || method == "info") {
			owner := tsx.FindAncestor(node, ast.IsFunctionLike)
			if owner == nil || ast.IsFunctionDeclaration(owner) || ast.IsVariableDeclaration(owner.Parent) ||
				(utilityReason == testRunnerReason && nodeTestCallback(hoisted, sourceFile, owner)) {
				finding.Set("contextualReason", utilityReason)
			}
		} else if problemReportMethods[method] && !hasLoggerImport() && bindings.replacementForConsoleMethod(hoisted, sourceFile, node, method) == nil && lacksLogger() {
			finding.Set("contextualReason", noLoggerReason)
		} else if method == "error" && isGuardedEntryCatch(node, sourceFile) {
			finding.Set("contextualReason", guardedEntryReason)
		} else if method == "log" {
			if owner := tsx.FindAncestor(node, ast.IsFunctionLike); owner != nil && ast.IsMethodDeclaration(owner) && ast.IsClassLike(owner.Parent) {
				if playwrightReportOutput(sourceFile, owner) {
					finding.Set("contextualReason", "A Playwright reporter can write its final report to standard output.")
				} else if args := tsx.Arguments(node); desktop() && len(args) == 1 && addsWords(args[0]) {
					finding.Set("contextualReason", "This method belongs to an Electron desktop package and may print application diagnostics.")
				}
			}
		}
		findings = append(findings, finding)
	})
	if len(findings) > 0 && architecture.IsCliOnlyReachableHelper(fileSystem, sourceFile, file, policy.ScanResolver) {
		return []*rule.Finding{}
	}
	return findings
}
