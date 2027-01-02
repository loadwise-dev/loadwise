// Which logged values are a readable credential beyond doubt: the expression itself carries a name only a credential
// has, its type is text, and nothing masks it before the log is written.
package scopedrizzle

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// `token`, `secret`, `cookie` and `authorization` also name ids, preferences and public values, and `pwd` the
	// working directory, so they report without confirming.
	credentialOnlyName = jsre.MustCompile(`^(?:password|passwd|accessToken|refreshToken|idToken|apiKey|privateKey|cardNumber|cvv|ssn)$`, "i")
	// Without a type these may be a database record or a key object.
	recordName   = jsre.MustCompile(`^(?:apiKey|privateKey|accessToken|refreshToken|idToken)$`, "i")
	recordMethod = jsre.MustCompile(`^(?:find|create|insert|upsert|update|save|select|import)(?:[A-Z]\w*)?$`, "")
	// Build tools put these variables into the browser bundle.
	bundledVariable = jsre.MustCompile(`^(?:REACT_APP|VITE|GATSBY|NUXT|EXPO|VUE_APP)_`, "")

	// What holds the value: texts about a password, public browser settings and already masked copies.
	otherHolder = jsre.MustCompile(`(?:^| )(?:errors?|messages?|labels?|translations?|i18n|strings?|rules?|routes?|paths?|schema|schemas|placeholders?|touched|dirty|hints?|validators?|validation|fields|masked|redacted|redact|mask|safe|sanitized|sanitize|public|firebase|mocks?|fake|examples?)(?: |$)`, "")
	maskingName = jsre.MustCompile(`(?:^| )(?:mask|masked|redact|redacted|obfuscate|obscure|hide|censor|sanitize|scrub|hash|encrypt|digest|fingerprint|truncate|shorten|abbreviate|preview)(?: |$)`, "")
	maskingText = jsre.MustCompile(`\*{3}|•|redacted|\bhidden\b|masked`, "i")
	// `key.slice(-4)` and `key.slice(0, 6)` keep a recognisable piece; `header.slice(7)` only drops `Bearer `.
	partialCopy = jsre.MustCompile(`\.(?:slice|substring|substr)\(\s*(?:-[1-6]|0\s*,\s*\d)\s*\)`, "")

	developmentWord   = jsre.MustCompile(`(?:^| )(?:debug|debugging|dev|development|test|testing|localhost)(?: |$)`, "")
	redactingLogger   = jsre.MustCompile(`redact|maskvalue|censor|scrub|(?:mask|sanitiz|filter)\w*(?:log|secret|sensitive|password|credential|token)|sensitive_?(?:key|field|data|info)`, "i")
	maskingBody       = jsre.MustCompile(`mask|redact|sanitiz|censor|scrub`, "i")
	redactionSettings = rule.NewKey[bool](unitID + ".redactionSettings")
)

// logsCredential holds when the logged expression itself, not only the key it is logged under, is a credential in
// readable form. Names are compared before any type is asked for.
func logsCredential(node *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	value := node
	if ast.IsPropertyAssignment(node) {
		value = sharedmisc.UnwrapExpression(node.Initializer())
	}
	name := lastSegment(value)
	if !credentialOnlyName.Test(name) && (bundledVariable.Test(name) || !isSecretVariable(value, name, typeChecker)) {
		return false
	}
	if !ast.IsIdentifier(value) && otherHolder.Test(wordsOf(value.Expression())) {
		return false
	}
	return !onlyForDevelopment(call) && isReadableText(value, name, typeChecker) && !isMaskedBefore(value, call, typeChecker) &&
		!loggerRedacts(node, call, context)
}

func wordsOf(node *ast.Node) string {
	return strings.Join(secexposure.NameWords(tsx.Text(ast.GetSourceFileOfNode(node), node)), " ")
}

// isReadableText: an untyped card number may be a playing card, and a fixed text (`'set' | 'missing'`), a record or a key object is not the credential in readable form.
func isReadableText(value *ast.Node, name string, typeChecker *checker.Checker) bool {
	valueType := typeChecker.GetTypeAtLocation(value)
	if ast.IsShorthandPropertyAssignment(tsx.Parent(value)) {
		// The property's own type is widened: `{ apiKey }` of `'set' | 'missing'` is a string.
		if symbol := sharedmisc.SymbolOf(value, typeChecker); symbol != nil {
			valueType = typeChecker.GetTypeOfSymbolAtLocation(symbol, value)
		}
	}
	if valueType.Flags()&checker.TypeFlagsAnyOrUnknown != 0 {
		return !strings.EqualFold(name, "cardNumber") && !(recordName.Test(name) && comesFromRecordCall(value, typeChecker))
	}
	parts := []*checker.Type{valueType}
	if valueType.IsUnion() {
		parts = valueType.Types()
	}
	readable := false
	for _, part := range parts {
		switch {
		case isOpenText(part):
			readable = true
		case part.Flags()&checker.TypeFlagsObject != 0:
			return false
		}
	}
	return readable
}

// isOpenText accepts `string`, a template type such as `cal_${string}` and a branded string.
func isOpenText(part *checker.Type) bool {
	if part.Flags()&checker.TypeFlagsIntersection != 0 {
		return slices.ContainsFunc(part.Types(), isOpenText)
	}
	return part.Flags()&(checker.TypeFlagsString|checker.TypeFlagsTemplateLiteral|checker.TypeFlagsStringMapping) != 0
}

// `const apiKey = await prisma.apiKey.create(...)` without Prisma's types is a row.
func comesFromRecordCall(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(value) {
		return false
	}
	created := secexposure.UnwrapAwaited(sharedmisc.ConstInitializer(value, typeChecker))
	if created == nil || !ast.IsCallExpression(created) {
		return false
	}
	method, _ := secexposure.MethodName(created)
	return recordMethod.Test(method)
}

// isMaskedBefore follows the logged variable, or the object it is read from, to what the function assigned to it.
func isMaskedBefore(value *ast.Node, call *ast.Node, typeChecker *checker.Checker) bool {
	root := value
	for ast.IsPropertyAccessExpression(root) || ast.IsElementAccessExpression(root) {
		root = sharedmisc.UnwrapExpression(root.Expression())
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	symbol := sharedmisc.SymbolOf(root, typeChecker)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil && masks(declaration.Initializer()) {
		return true
	}
	scope := coresyntaxast.EnclosingFunction(call)
	name := declaration.Name()
	if scope == nil || name == nil || !ast.IsIdentifier(name) {
		return false
	}
	return slices.ContainsFunc(coresyntaxast.ReferencesOf(name, scope, typeChecker), func(reference *ast.Node) bool {
		target := reference
		for parent := tsx.Parent(target); parent != nil && ast.IsPropertyAccessExpression(parent); parent = tsx.Parent(parent) {
			target = parent
		}
		assignment := tsx.Parent(target)
		return assignment != nil && ast.IsBinaryExpression(assignment) && assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			tsx.Unreparse(assignment.AsBinaryExpression().Left) == target && assignment.Pos() < call.Pos() &&
			masks(assignment.AsBinaryExpression().Right)
	})
}

// masks holds for an expression whose result no longer shows the whole value.
func masks(expression *ast.Node) bool {
	value := secexposure.UnwrapAwaited(expression)
	if value == nil {
		return false
	}
	text := tsx.Text(ast.GetSourceFileOfNode(value), value)
	if maskingText.Test(text) {
		return true
	}
	if !ast.IsCallExpression(value) {
		return false
	}
	return maskingName.Test(strings.Join(secexposure.NameWords(lastSegment(sharedmisc.UnwrapExpression(value.Expression()))), " ")) || partialCopy.Test(text)
}

// `if (isDev) console.log(password)`: the shared production guard reads NODE_ENV, this one the switches projects name
// themselves.
func onlyForDevelopment(call *ast.Node) bool {
	return ast.FindAncestor(call, func(node *ast.Node) bool {
		parent := tsx.Parent(node)
		if parent == nil {
			return false
		}
		var condition *ast.Node
		switch {
		case ast.IsIfStatement(parent):
			condition = parent.Expression()
		case ast.IsConditionalExpression(parent):
			condition = parent.AsConditionalExpression().Condition
		case ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken:
			condition = parent.AsBinaryExpression().Left
		}
		return condition != nil && condition != node && developmentWord.Test(wordsOf(condition))
	}) != nil
}

// loggerRedacts holds when the project's own logger method masks what it writes, or the project configures redaction
// and the value is a named property such a setting can cover. The global console writes everything as it is.
func loggerRedacts(node *ast.Node, call *ast.Node, context *model.SecurityRuleContext) bool {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) &&
		coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(callee.Expression()), "console", context.Checker) {
		return false
	}
	if signature := context.Checker.GetResolvedSignature(call); signature != nil {
		declaration := signature.Declaration()
		if declaration != nil && ast.IsFunctionLike(declaration) && queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) &&
			maskingBody.Test(tsx.Text(ast.GetSourceFileOfNode(declaration), declaration)) {
			return true
		}
	}
	isNamed := ast.FindAncestor(node, func(ancestor *ast.Node) bool {
		return ancestor == call || ast.IsObjectLiteralExpression(ancestor)
	}) != call
	return isNamed && redactionSettings.InProgram(context.Program, func() bool {
		return slices.ContainsFunc(context.Program.TS.GetSourceFiles(), func(source *ast.SourceFile) bool {
			return queryloopsguard.IsProjectSource(source) && redactingLogger.Test(source.Text())
		})
	})
}
