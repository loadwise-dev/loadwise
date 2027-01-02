// secret-in-log: a credential-like value passed to a logger call.
package scopedrizzle

import (
	"cmp"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/loggerconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const loggingRuleId = "secret-in-log"

var logMethods = jskit.SetOf("log", "info", "debug", "warn", "error", "verbose", "trace", "fatal")

// The full last name segment; `tokenId`, `hasPassword` and `tokens` describe the secret without
// being it.
var secretNamePattern = jsre.MustCompile(`^(?:password|passwd|pwd|secret|clientSecret|token|accessToken|refreshToken|idToken|apiKey|authorization|cookie|privateKey|cardNumber|cvv|ssn)$`, "i")
var loggerNamePattern = jsre.MustCompile(`^(?:console|log|logger|_logger)$|Logger$`, "")
var requestPattern = jsre.MustCompile(`^(?:req|request)$`, "")
var requestObjectNames = jskit.SetOf("body", "headers")

// joiningOperators is a read-only constant.
func isJoiningOperator(kind ast.Kind) bool {
	return kind == ast.KindPlusToken || kind == ast.KindQuestionQuestionToken || kind == ast.KindBarBarToken
}

// `process.env.JWT_SECRET`, `process.env.STRIPE_API_KEY`: a secret by the last words of its conventional name.
// `_PUBLIC_` marks the variables a framework ships to the browser.
var secretVariablePattern = jsre.MustCompile(`^(?!.*(?:^|_)PUBLIC_).*(?:^|_)(?:PASSWORD|PASSWD|SECRET|TOKEN|PRIVATE_KEY|SECRET_KEY|ACCESS_KEY|API_KEY)$`, "")

const nonProductionReason = "Logged only outside production."
const wholeRequestReason = "The whole request is logged; confirm it carries no credentials."

var commandSource = jsre.MustCompile(`\.command\.[cm]?[jt]s$`, "i")
var commandPackages = jskit.SetOf("commander", "nest-commander")
var credentialFactory = jsre.MustCompile(`^(?:generate|create|issue|mint)(?:[A-Z]\w*)?(?:Token|Key|Secret|Password)$`, "")

// A library logger's `child(bindings)` writes the bindings into every later line. ok is false for undefined.
func childLibrary(call *ast.Node, typeChecker *checker.Checker) (library string, ok bool) {
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "child" || len(tsx.Arguments(call)) == 0 {
		return "", false
	}
	return loggerconfig.LoggerLibraryOf(callee, typeChecker)
}

// A logger named like one, or any receiver whose method a logging library declares.
func isLoggerCall(call *ast.Node, typeChecker *checker.Checker) bool {
	callee := sharedmisc.UnwrapExpression(expressionOf(call))
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	method := callee.Name().Text()
	if !logMethods[method] {
		return false
	}
	receiver := sharedmisc.UnwrapExpression(expressionOf(callee))
	name := ""
	if ast.IsIdentifier(receiver) {
		name = receiver.Text()
	} else if ast.IsPropertyAccessExpression(receiver) {
		name = receiver.Name().Text()
	}
	if loggerNamePattern.Test(name) {
		return true
	}
	_, found := loggerconfig.LoggerLibraryOf(callee, typeChecker)
	return found
}

func isScalarType(node *ast.Node, typeChecker *checker.Checker) bool {
	typ := typeChecker.GetTypeAtLocation(node)
	return typ.Flags()&(checker.TypeFlagsNumberLike|checker.TypeFlagsBooleanLike|checker.TypeFlagsBigIntLike) != 0
}

// lastSegment returns "" for undefined: every reader treats an empty name like a missing one.
func lastSegment(node *ast.Node) string {
	if ast.IsIdentifier(node) {
		return node.Text()
	}
	if ast.IsPropertyAccessExpression(node) {
		return node.Name().Text()
	}
	if ast.IsElementAccessExpression(node) {
		if argument := tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression); ast.IsStringLiteralLike(argument) {
			return argument.Text()
		}
	}
	return ""
}

// isSecretVariable is a read of a secret-named variable of `process.env`.
func isSecretVariable(node *ast.Node, name string, typeChecker *checker.Checker) bool {
	if !secretVariablePattern.Test(name) || !(ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) {
		return false
	}
	environment := sharedmisc.UnwrapExpression(expressionOf(node))
	return lastSegment(environment) == "env" && ast.IsPropertyAccessExpression(environment) &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(expressionOf(environment)), "process", typeChecker)
}

func isJsonStringify(node *ast.Node) bool {
	callee := sharedmisc.UnwrapExpression(expressionOf(node))
	return ast.IsPropertyAccessExpression(callee) &&
		callee.Name().Text() == "stringify" &&
		ast.IsIdentifier(expressionOf(callee)) &&
		expressionOf(callee).Text() == "JSON"
}

// A replacer function that names a secret, as in `(key, value) => (/password/i.test(key) ? '***' :
// value)`.
var maskedSecretWords = jsre.MustCompile(`password|passwd|secret|token|authorization|apikey|api_key|cookie`, "i")

func isMaskingReplacer(argument *ast.Node, typeChecker *checker.Checker) bool {
	replacer := sharedmisc.UnwrapExpression(argument)
	if replacer != nil && ast.IsIdentifier(replacer) {
		var declaration *ast.Node
		if symbol := typeChecker.GetSymbolAtLocation(replacer); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration != nil && ast.IsVariableDeclaration(declaration) {
			replacer = sharedmisc.UnwrapExpression(declaration.Initializer())
		} else {
			replacer = declaration
		}
	}
	return replacer != nil && ast.IsFunctionLike(replacer) && maskedSecretWords.Test(tsx.Text(ast.GetSourceFileOfNode(replacer), replacer))
}

func isWholeRequest(node *ast.Node, typeChecker *checker.Checker) bool {
	expression := sharedmisc.UnwrapExpression(node)
	if ast.IsCallExpression(expression) && isJsonStringify(expression) {
		arguments := tsx.Arguments(expression)
		if isMaskingReplacer(argumentAt(arguments, 1), typeChecker) {
			return false
		}
		expression = sharedmisc.UnwrapExpression(argumentAt(arguments, 0))
	}
	if expression == nil {
		return false
	}
	if !ast.IsPropertyAccessExpression(expression) || !requestObjectNames[expression.Name().Text()] {
		return false
	}
	rootName, _ := secexposure.ChainRootName(expression)
	return requestPattern.Test(rootName)
}

// secretSite is SecretSite: a secret-named value in a logged argument. node is the expression, or the object property
// that holds it.
type secretSite struct {
	node *ast.Node
	name string
	// at is where to report a secret read through a `const` alias or spread rather than written in place; nil when undefined.
	at   *ast.Node
	path bindingPath
}

func isNullishArgument(argument *ast.Node, typeChecker *checker.Checker) bool {
	if argument == nil {
		return true
	}
	value := sharedmisc.UnwrapExpression(argument)
	if value.Kind == ast.KindNullKeyword {
		return true
	}
	return ast.IsIdentifier(value) && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

// lastSpreadPosition is the index of the last spread among the properties, -1 without one.
func lastSpreadPosition(properties []*ast.Node) int {
	for index := len(properties) - 1; index >= 0; index-- {
		if ast.IsSpreadAssignment(properties[index]) {
			return index
		}
	}
	return -1
}

func collectSecrets(expression *ast.Node, secrets *[]secretSite, typeChecker *checker.Checker, serialized bool) {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil {
		return
	}
	if ast.IsCallExpression(node) && isJsonStringify(node) {
		callee := sharedmisc.UnwrapExpression(expressionOf(node))
		arguments := tsx.Arguments(node)
		if ast.IsPropertyAccessExpression(callee) &&
			ast.IsIdentifier(expressionOf(callee)) &&
			coresyntaxast.IsUnshadowedGlobal(expressionOf(callee), "JSON", typeChecker) &&
			isNullishArgument(argumentAt(arguments, 1), typeChecker) {
			var payload *ast.Node
			if first := argumentAt(arguments, 0); first != nil {
				payload = sharedmisc.UnwrapExpression(first)
			}
			if payload != nil && (ast.IsObjectLiteralExpression(payload) || ast.IsArrayLiteralExpression(payload)) {
				collectSecrets(payload, secrets, typeChecker, true)
			}
		}
		return
	}
	if ast.IsTemplateExpression(node) {
		for _, span := range node.AsTemplateExpression().TemplateSpans.Nodes {
			collectSecrets(span.Expression(), secrets, typeChecker, serialized)
		}
		return
	}
	if ast.IsBinaryExpression(node) && isJoiningOperator(node.AsBinaryExpression().OperatorToken.Kind) {
		binary := node.AsBinaryExpression()
		collectSecrets(binary.Left, secrets, typeChecker, serialized)
		collectSecrets(binary.Right, secrets, typeChecker, serialized)
		return
	}
	if ast.IsArrayLiteralExpression(node) {
		for _, element := range node.Elements() {
			collectSecrets(element, secrets, typeChecker, serialized)
		}
		return
	}
	if ast.IsObjectLiteralExpression(node) {
		properties := node.Properties()
		// A custom toJSON decides what JSON.stringify emits, so the sibling properties may never be logged.
		// Raw logger arguments are inspected instead, so toJSON does not protect them.
		if serialized && someOf(properties, func(property *ast.Node) bool {
			name := property.Name()
			if name == nil {
				return false
			}
			text, ok := secexposure.NameText(name)
			return ok && text == "toJSON"
		}) {
			return
		}
		// A later spread may overwrite an earlier property (`{ token, ...redacted }`), so serialized
		// properties written before a spread are skipped rather than risk a false positive.
		lastSpreadIndex := -1
		if serialized {
			lastSpreadIndex = lastSpreadPosition(properties)
		}
		for index, property := range properties {
			if index < lastSpreadIndex {
				continue
			}
			collectProperty(property, secrets, typeChecker, serialized)
		}
		return
	}
	if !ast.IsIdentifier(node) && !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return
	}
	name := lastSegment(node)
	if secretNamePattern.Test(name) || isSecretVariable(node, name, typeChecker) {
		*secrets = append(*secrets, secretSite{node: node, name: name})
	}
}

func collectProperty(property *ast.Node, secrets *[]secretSite, typeChecker *checker.Checker, serialized bool) {
	if ast.IsShorthandPropertyAssignment(property) {
		if secretNamePattern.Test(property.Name().Text()) {
			*secrets = append(*secrets, secretSite{node: property, name: property.Name().Text()})
		}
		return
	}
	if ast.IsSpreadAssignment(property) {
		return
	}
	if !ast.IsPropertyAssignment(property) {
		return
	}
	value := sharedmisc.UnwrapExpression(property.Initializer())
	key, _ := secexposure.NameText(property.Name())
	// JSON.stringify omits properties whose value is undefined, so nothing is logged for them.
	if serialized && ast.IsIdentifier(value) && coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
		return
	}
	isReference := ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value)
	if isReference && key != "" && secretNamePattern.Test(key) {
		*secrets = append(*secrets, secretSite{node: property, name: key})
	} else {
		collectSecrets(value, secrets, typeChecker, serialized)
	}
}

// Child bindings stay on every later line, so a `const` object or a spread handed to `child(...)` is
// read too; its secrets are reported at the reference in the call.
const maxBindingDepth = 3

// childBindingPath is `path && [...path, key]`; key is nil for undefined.
func childBindingPath(path bindingPath, key *string) bindingPath {
	if !path.defined {
		return path
	}
	appended := append([]bindingKey{}, path.keys...)
	if key == nil {
		appended = append(appended, bindingKey{})
	} else {
		appended = append(appended, bindingKey{name: *key, defined: true})
	}
	return bindingPath{keys: appended, defined: true}
}

// collectOptions is the destructured options object of collect: a fresh object means a new Set and false.
type collectOptions struct {
	writtenKeys   *jskit.Set[string]
	spreadIndices bool
}

func freshCollectOptions() collectOptions {
	return collectOptions{writtenKeys: jskit.NewSet[string]()}
}

func collectBindingSecrets(argument *ast.Node, secrets *[]secretSite, typeChecker *checker.Checker) {
	groups := [][]secretSite{}

	record := func(found []secretSite, path bindingPath, at *ast.Node) {
		if len(found) > 0 {
			group := make([]secretSite, len(found))
			for index, site := range found {
				site.at = at
				site.path = path
				group[index] = site
			}
			groups = append(groups, group)
		}
	}

	var collect func(value *ast.Node, path bindingPath, at *ast.Node, depth int, options collectOptions) bool
	var collectProperties func(bindings *ast.Node, path bindingPath, at *ast.Node, depth int, writtenKeys *jskit.Set[string]) bool
	var checkPropertyValue func(property *ast.Node, nestedPath bindingPath, at *ast.Node, depth int)

	collect = func(value *ast.Node, path bindingPath, at *ast.Node, depth int, options collectOptions) bool {
		bindings := sharedmisc.UnwrapExpression(value)
		var aliased *ast.Node
		if ast.IsIdentifier(bindings) && depth < maxBindingDepth {
			aliased = loggerconfig.OptionObject(bindings, typeChecker)
		}
		if aliased != nil && (ast.IsObjectLiteralExpression(aliased) || ast.IsArrayLiteralExpression(aliased) || ast.IsIdentifier(aliased)) {
			reportAt := at
			if reportAt == nil {
				reportAt = bindings
			}
			return collect(aliased, path, reportAt, depth+1, collectOptions{writtenKeys: options.writtenKeys, spreadIndices: options.spreadIndices})
		}

		if ast.IsArrayLiteralExpression(bindings) {
			elements := bindings.Elements()
			firstSpread := findIndexOf(elements, ast.IsSpreadElement)
			for index := len(elements) - 1; index >= 0; index-- {
				element := elements[index]
				var key *string
				if !options.spreadIndices && (firstSpread == -1 || index < firstSpread) {
					indexText := strconv.Itoa(index)
					key = &indexText
				}
				if ast.IsSpreadElement(element) {
					collect(element.Expression(), path, cmp.Or(at, element), depth+1, collectOptions{writtenKeys: jskit.NewSet[string](), spreadIndices: true})
				} else {
					collect(element, childBindingPath(path, key), at, depth, freshCollectOptions())
				}
			}
			return false
		}

		if !ast.IsObjectLiteralExpression(bindings) {
			found := []secretSite{}
			collectSecrets(bindings, &found, typeChecker, false)
			recordPath := path
			if options.spreadIndices {
				recordPath = childBindingPath(path, nil)
			}
			record(found, recordPath, at)
			return false
		}

		objectPath := path
		if options.spreadIndices {
			objectPath = bindingPath{}
		}
		return collectProperties(bindings, objectPath, at, depth, options.writtenKeys)
	}

	collectProperties = func(bindings *ast.Node, path bindingPath, at *ast.Node, depth int, writtenKeys *jskit.Set[string]) bool {
		// Visit the last writer of a known key first, including keys supplied by readable spreads.
		properties := bindings.Properties()
		for position := len(properties) - 1; position >= 0; position-- {
			property := properties[position]
			if ast.IsSpreadAssignment(property) {
				reportAt := at
				if reportAt == nil {
					reportAt = property.Expression()
				}
				collect(property.Expression(), path, reportAt, depth+1, collectOptions{writtenKeys: writtenKeys})
				continue
			}
			key, hasKey := coresyntaxast.StaticPropertyName(property.Name(), typeChecker)
			if hasKey && writtenKeys.Has(key) {
				continue
			}
			if hasKey &&
				(ast.IsPropertyAssignment(property) ||
					ast.IsShorthandPropertyAssignment(property) ||
					ast.IsGetAccessorDeclaration(property)) {
				writtenKeys.Add(key)
			}
			var keyReference *string
			if hasKey {
				keyReference = &key
			}
			checkPropertyValue(property, childBindingPath(path, keyReference), at, depth)
			// An unresolved computed property name cannot be shown to overwrite earlier known properties.
		}
		return true
	}

	checkPropertyValue = func(property *ast.Node, nestedPath bindingPath, at *ast.Node, depth int) {
		if ast.IsGetAccessorDeclaration(property) {
			if value := coresyntaxast.DirectGetterValue(property); value != nil {
				collect(value, nestedPath, at, depth, freshCollectOptions())
			}
			return
		}
		var initializer *ast.Node
		if ast.IsPropertyAssignment(property) {
			initializer = sharedmisc.UnwrapExpression(property.Initializer())
		}
		if initializer != nil && (ast.IsObjectLiteralExpression(initializer) || ast.IsArrayLiteralExpression(initializer)) {
			collect(initializer, nestedPath, at, depth, freshCollectOptions())
			return
		}
		found := []secretSite{}
		collectProperty(property, &found, typeChecker, false)
		if len(found) == 0 && initializer != nil && ast.IsIdentifier(initializer) {
			var literal *ast.Node
			if depth < maxBindingDepth {
				literal = loggerconfig.OptionObject(initializer, typeChecker)
			}
			if literal != nil && (ast.IsObjectLiteralExpression(literal) || ast.IsArrayLiteralExpression(literal)) {
				reportAt := at
				if reportAt == nil {
					reportAt = initializer
				}
				collect(literal, nestedPath, reportAt, depth+1, freshCollectOptions())
			}
		}
		record(found, nestedPath, at)
	}

	collect(argument, bindingPath{defined: true}, nil, 0, freshCollectOptions())
	for position := len(groups) - 1; position >= 0; position-- {
		*secrets = append(*secrets, groups[position]...)
	}
}

func requestObjectText(argument *ast.Node) string {
	expression := sharedmisc.UnwrapExpression(argument)
	if ast.IsCallExpression(expression) {
		target := sharedmisc.UnwrapExpression(argumentAt(tsx.Arguments(expression), 0))
		return tsx.Text(ast.GetSourceFileOfNode(target), target)
	}
	return tsx.Text(ast.GetSourceFileOfNode(expression), expression)
}

func isCommandOutput(call *ast.Node, sourceFile *ast.SourceFile) bool {
	callee := expressionOf(call)
	calledName := ""
	if ast.IsPropertyAccessExpression(callee) {
		calledName = callee.Name().Text()
	}
	if !commandSource.Test(sourceFile.FileName()) || !(ast.IsPropertyAccessExpression(callee) && calledName == "log") {
		return false
	}
	return someOf(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsImportDeclaration(statement) &&
			ast.IsStringLiteral(statement.ModuleSpecifier()) &&
			commandPackages[statement.ModuleSpecifier().Text()]
	})
}

func isNewCredential(node *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	value := node
	if ast.IsShorthandPropertyAssignment(node) {
		value = node.Name()
	}
	binding := value
	if ast.IsPropertyAccessExpression(value) {
		binding = sharedmisc.UnwrapExpression(expressionOf(value))
	}
	if !ast.IsIdentifier(binding) {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(binding); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	if tsx.FindAncestor(declaration, ast.IsFunctionLike) != tsx.FindAncestor(call, ast.IsFunctionLike) {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if initializer != nil && ast.IsAwaitExpression(initializer) {
		initializer = sharedmisc.UnwrapExpression(initializer.Expression())
	}
	if initializer == nil || !ast.IsCallExpression(initializer) {
		return false
	}
	factory := lastSegment(sharedmisc.UnwrapExpression(expressionOf(initializer)))
	return factory != "" && credentialFactory.Test(factory)
}

// loggedTarget is the `{ library, logged }` object loggedArguments returns; hasLibrary is false for an undefined library.
type loggedTarget struct {
	library    string
	hasLibrary bool
	logged     []*ast.Node
}

// The arguments a call writes to the log, and for a child logger the library that created it. nil is undefined.
func loggedArguments(call *ast.Node, typeChecker *checker.Checker) *loggedTarget {
	arguments := tsx.Arguments(call)
	library, hasLibrary := childLibrary(call, typeChecker)
	if hasLibrary {
		logged := arguments
		if len(logged) > 1 {
			logged = logged[:1]
		}
		return &loggedTarget{library: library, hasLibrary: true, logged: logged}
	}
	if isLoggerCall(call, typeChecker) {
		return &loggedTarget{logged: arguments}
	}
	return nil
}

// pino censors the paths of a `redact` option set on the child or a logger it descends from.
func isRedacted(site secretSite, call *ast.Node, target *loggedTarget, typeChecker *checker.Checker) bool {
	return target.hasLibrary && target.library == "pino" && redactionCovers(call, site.path, typeChecker)
}

func loggingCheck(call *ast.Node, context *model.SecurityRuleContext) {
	typeChecker := context.Checker
	target := loggedArguments(call, typeChecker)
	if target == nil {
		return
	}
	commandOutput := isCommandOutput(call, context.File)
	runtime := sharedmisc.ClassifyExecutionContextOf(context.Context, context.File, nil).Runtime
	quietReason := ""
	if runtime == sharedmisc.RuntimeCLITooling || runtime == sharedmisc.RuntimeTestFixture {
		quietReason = "Runs in CLI or test tooling rather than a server request path."
	} else if context.FileContext != nil && context.FileContext.UnderNonProductionGuard(call) {
		quietReason = nonProductionReason
	}
	for _, argument := range target.logged {
		if isWholeRequest(argument, typeChecker) {
			name := requestObjectText(argument)
			reason := quietReason
			if reason == "" {
				reason = wholeRequestReason
			}
			context.Report(argument, loggingRuleId, messageFor(name), reason, nil)
			continue
		}
		secrets := []secretSite{}
		if !target.hasLibrary {
			collectSecrets(argument, &secrets, typeChecker, false)
		} else {
			collectBindingSecrets(argument, &secrets, typeChecker)
		}
		for _, site := range secrets {
			node, name := site.node, site.name
			if commandOutput && isNewCredential(node, call, typeChecker) {
				continue
			}
			if isRedacted(site, call, target, typeChecker) {
				continue
			}
			scalarNode := node
			if ast.IsShorthandPropertyAssignment(node) {
				scalarNode = node.Name()
			}
			if isScalarType(scalarNode, typeChecker) {
				continue
			}
			var details *rule.Object
			if quietReason == "" && logsCredential(scalarNode, call, context) {
				details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", ruleproof.LoggedCredential)
			}
			context.Report(cmp.Or(site.at, node), loggingRuleId, messageFor(name), quietReason, details)
		}
	}
}

func messageFor(name string) string {
	return "`" + name + "` is written to the log, where it outlives the request and is readable by anyone with log access. Log an identifier or a redacted value instead."
}
