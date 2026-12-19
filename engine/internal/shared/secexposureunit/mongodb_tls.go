// Port of lib/security/auth-crypto/mongodb-tls.ts.
// MongoDB driver and Mongoose TLS options, and connection-string parameters, that skip certificate
// or hostname verification.
package secexposureunit

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/authcryptosecrets"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Options that turn verification off when true; `sslValidate` is the driver 4 name, off when false.
var mongoInsecureWhenTrue = []string{"tlsAllowInvalidCertificates", "tlsAllowInvalidHostnames", "tlsInsecure"}

const (
	mongoLegacyValidateOption = "sslValidate"
	// mongoSubstitution stands in for a template substitution, whose value is unknown.
	mongoSubstitution = "\u0000"
)

var mongoConnectionString = jsre.MustCompile(`^mongodb(?:\+srv)?:\/\/`, "i")

func mongoMessage(option string, isMongo bool) string {
	if isMongo {
		return "The MongoDB option `" + option + "` turns off TLS certificate or hostname verification. Remove it and pass the private CA with `tlsCAFile` instead."
	}
	return "The option `" + option + "` turns off TLS certificate or hostname verification. Remove it and trust the private CA through the client's CA option instead."
}

func usesMongo(context *model.SecurityRuleContext) bool {
	return secexposure.FileMentions(context.File, []string{"mongo", "Mongo"})
}

// disabledValueOf is the value an insecure option turns verification off with; known is false for any other key.
func disabledValueOf(key string) (disabledValue bool, known bool) {
	if slices.Contains(mongoInsecureWhenTrue, key) {
		return true, true
	}
	if key == mongoLegacyValidateOption {
		return false, true
	}
	return false, false
}

// An override counts only when its value is known: a safe one turns verification back on, an
// unsafe one is reported where it is written. Spreads and computed values may hold anything.
// effective is nil for both 'unknown' and undefined.
func isKnownSetting(effective *ast.Node, typeChecker *checker.Checker) bool {
	if effective == nil {
		return false
	}
	if !ast.IsPropertyAssignment(effective) && !ast.IsShorthandPropertyAssignment(effective) {
		return false
	}
	return authcryptosecrets.SettingValue(effective, typeChecker) != nil
}

// `{ ...{ tlsInsecure: true }, tlsInsecure: false }`: an enclosing object the literal is spread into
// may replace the option with a later property whose value is known.
func isReplacedByEnclosingObject(property *ast.Node, key string, context *model.SecurityRuleContext) bool {
	value := tsx.Parent(property)
	for {
		for parent := tsx.Parent(value); parent != nil && ast.IsOuterExpression(parent, ast.OEKAll); parent = tsx.Parent(value) {
			value = parent
		}
		spread := tsx.Parent(value)
		if spread == nil || !ast.IsSpreadAssignment(spread) {
			return false
		}
		enclosing := tsx.Parent(spread)
		effective, _ := coresyntaxast.EffectiveProperty(enclosing, key, nil, 0)
		if effective != property && isKnownSetting(effective, context.Checker) {
			return true
		}
		value = enclosing
	}
}

// CheckMongoTlsOption is checkMongoTlsOption of mongodb-tls.ts. The property is a PropertyAssignment or
// ShorthandPropertyAssignment.
func CheckMongoTlsOption(property *ast.Node, context *model.SecurityRuleContext) {
	key, hasKey := coresyntaxast.StaticPropertyName(property.Name(), nil)
	if !hasKey {
		return
	}
	disabledValue, known := disabledValueOf(key)
	if !known {
		return
	}
	setting := authcryptosecrets.SettingValue(property, context.Checker)
	if setting == nil || *setting != disabledValue {
		return
	}
	if effective, _ := coresyntaxast.EffectiveProperty(tsx.Parent(property), key, nil, 0); effective != property || isReplacedByEnclosingObject(property, key, context) {
		return
	}
	if authcryptosecrets.IsOverriddenAtEveryUse(property, key, context, func(effective *ast.Node) bool {
		return isKnownSetting(effective, context.Checker)
	}) {
		return
	}
	if key == mongoLegacyValidateOption && !usesMongo(context) {
		return
	}
	message := mongoMessage(key, usesMongo(context))
	authcryptosecrets.ReportTlsOverride(property, context, &message)
}

// CheckMongoTlsAssignment is checkMongoTlsAssignment of mongodb-tls.ts: `options.tlsInsecure = true` or
// `options.sslValidate = false`, in a file that uses MongoDB: a member assignment has no object literal to tell the
// driver apart.
func CheckMongoTlsAssignment(assignment *ast.Node, context *model.SecurityRuleContext) {
	binary := assignment.AsBinaryExpression()
	if binary.OperatorToken.Kind != ast.KindEqualsToken {
		return
	}
	target := ast.SkipOuterExpressions(binary.Left, ast.OEKAll)
	if !ast.IsPropertyAccessExpression(target) && !ast.IsElementAccessExpression(target) {
		return
	}
	var computed *ast.Node
	if ast.IsElementAccessExpression(target) {
		computed = secexposure.ResolveConstant(target.AsElementAccessExpression().ArgumentExpression, context.Checker, 0)
	}
	var key string
	var hasKey bool
	if computed != nil && ast.IsStringLiteralLike(computed) {
		key, hasKey = computed.Text(), true
	} else {
		key, hasKey = coresyntaxast.StaticMemberName(target)
	}
	if !hasKey {
		return
	}
	disabledValue, known := disabledValueOf(key)
	if !known || !usesMongo(context) {
		return
	}
	kind := secexposure.ResolveConstant(binary.Right, context.Checker, 0).Kind
	expected := ast.KindFalseKeyword
	if disabledValue {
		expected = ast.KindTrueKeyword
	}
	if kind == expected {
		authcryptosecrets.ReportTlsOverride(assignment, context, ptrOf(mongoMessage(key, true)))
	}
}

// `%74rue` is `true` to the driver; a malformed escape is left as written.
func decodeUriComponent(text string) string {
	if decoded, ok := jskit.DecodeURIComponent(text); ok {
		return decoded
	}
	return text
}

// The first insecure query option, with substitutions left unknown; "" is undefined.
func insecureUriOption(uri string) string {
	address, _, _ := strings.Cut(uri, "#")
	query := strings.Index(address, "?")
	if query < 0 {
		return ""
	}
	for _, parameter := range strings.Split(address[query+1:], "&") {
		separator := strings.Index(parameter, "=")
		if separator < 0 {
			continue
		}
		name := jskit.ToLowerCase(decodeUriComponent(parameter[:separator]))
		value := jskit.ToLowerCase(decodeUriComponent(parameter[separator+1:]))
		if name == jskit.ToLowerCase(mongoLegacyValidateOption) && value == "false" {
			return mongoLegacyValidateOption
		}
		option := ""
		for _, candidate := range mongoInsecureWhenTrue {
			if jskit.ToLowerCase(candidate) == name {
				option = candidate
				break
			}
		}
		if option != "" && value == "true" {
			return option
		}
	}
	return ""
}

// The text a template substitution provably inserts: a boolean, number or string literal.
func substitutionText(expression *ast.Node) string {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	switch value.Kind {
	case ast.KindTrueKeyword:
		return "true"
	case ast.KindFalseKeyword:
		return "false"
	}
	if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) {
		return value.Text()
	}
	return mongoSubstitution
}

// CheckMongoTlsUri is checkMongoTlsUri of mongodb-tls.ts: `mongodb://host/db?tls=true&tlsInsecure=true`, also as a
// template literal starting with the scheme, which is read once from its head. The scheme itself is the MongoDB
// evidence. The literal is a StringLiteral, NoSubstitutionTemplateLiteral or template text part.
func CheckMongoTlsUri(literal *ast.Node, context *model.SecurityRuleContext) {
	if ast.IsTemplateMiddle(literal) || ast.IsTemplateTail(literal) {
		return
	}
	if !mongoConnectionString.Test(literal.Text()) {
		return
	}
	var template *ast.Node
	if ast.IsTemplateHead(literal) {
		template = tsx.Parent(literal)
	}
	uri := literal.Text()
	if template != nil {
		var text strings.Builder
		text.WriteString(uri)
		for _, span := range template.AsTemplateExpression().TemplateSpans.Nodes {
			if ast.IsTemplateSpan(span) {
				text.WriteString(substitutionText(span.AsTemplateSpan().Expression))
			} else {
				text.WriteString(mongoSubstitution)
			}
			text.WriteString(span.AsTemplateSpan().Literal.Text())
		}
		uri = text.String()
	}
	option := insecureUriOption(uri)
	if option == "" {
		return
	}
	target := literal
	if template != nil {
		target = template
	}
	if !isSetByClientOptions(target, option, context) {
		authcryptosecrets.ReportTlsOverride(literal, context, ptrOf(mongoMessage(option, true)))
	}
}

func isMongoClientConstructor(call *ast.Node, context *model.SecurityRuleContext) bool {
	typeChecker := context.Checker
	constructor := secexposure.ResolveConstant(call.Expression(), typeChecker, 0)
	if ast.IsPropertyAccessExpression(constructor) || ast.IsElementAccessExpression(constructor) {
		owner := secexposure.ModuleBinding(secexposure.ResolveConstant(constructor.Expression(), typeChecker, 0), typeChecker)
		member, hasMember := coresyntaxast.StaticMemberName(constructor)
		return owner != nil && owner.Module == "mongodb" && owner.Exported != nil &&
			(*owner.Exported == "*" || *owner.Exported == "default") &&
			hasMember && member == "MongoClient"
	}
	binding := secexposure.ModuleBinding(constructor, typeChecker)
	return binding != nil && binding.Module == "mongodb" && binding.Exported != nil && *binding.Exported == "MongoClient"
}

func isMongoClientCall(call *ast.Node, context *model.SecurityRuleContext) bool {
	if ast.IsNewExpression(call) {
		return isMongoClientConstructor(call, context)
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	target := callee
	if ast.IsPropertyAccessExpression(callee) {
		target = ast.SkipOuterExpressions(callee.Expression(), ast.OEKAll)
	}
	binding := secexposure.ModuleBinding(target, context.Checker)
	if binding == nil {
		return false
	}
	exportedIs := func(name string) bool { return binding.Exported != nil && *binding.Exported == name }
	if ast.IsPropertyAccessExpression(callee) && !exportedIs("*") && !exportedIs("default") {
		return false
	}
	library := context.LibraryCall(call)
	if library == nil || library.Tier != model.LibraryCallTierImport || library.Module == nil || *library.Module != binding.Module {
		return false
	}
	method := library.Method
	if method == nil {
		method = library.Exported
	}
	return *library.Module == "mongoose" && method != nil && (*method == "connect" || *method == "createConnection")
}

// An inline literal or a local const object handed directly to a single client cannot be mutated
// through an earlier alias. A const binding alone says nothing about the object's fields.
func clientOptions(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	value := ast.SkipOuterExpressions(argument, ast.OEKAll)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	if !ast.IsIdentifier(value) {
		return nil
	}
	declaration := secexposure.VariableDeclarationOf(value, context.Checker)
	if declaration == nil || declaration.Initializer() == nil || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	if ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(argument) {
		return nil
	}
	if !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return nil
	}
	statement := declaration.Parent.Parent
	if ast.IsVariableStatement(statement) && slices.ContainsFunc(statement.ModifierNodes(), func(modifier *ast.Node) bool {
		return modifier.Kind == ast.KindExportKeyword
	}) {
		return nil
	}
	references := coresyntaxast.ReferencesOf(declaration.Name(), context.File.AsNode(), context.Checker)
	if slices.ContainsFunc(references, func(reference *ast.Node) bool { return reference != value }) {
		return nil
	}
	initializer := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
	if initializer.End() < context.Start(argument) && ast.IsObjectLiteralExpression(initializer) {
		return initializer
	}
	return nil
}

// A proven client's options take precedence over the connection string.
func isSetByClientOptions(uri *ast.Node, option string, context *model.SecurityRuleContext) bool {
	value := sharedmisc.OutermostExpression(uri)
	client := tsx.Parent(value)
	if client == nil || (!ast.IsNewExpression(client) && !ast.IsCallExpression(client)) {
		return false
	}
	arguments := tsx.Arguments(client)
	if len(arguments) == 0 || tsx.Unreparse(arguments[0]) != value {
		return false
	}
	if len(arguments) < 2 || !isMongoClientCall(client, context) {
		return false
	}
	options := clientOptions(arguments[1], context)
	if options == nil {
		return false
	}
	effective, _ := coresyntaxast.EffectiveProperty(options, option, nil, 0)
	return isKnownSetting(effective, context.Checker)
}

// ptrOf is the address of a copy of value, for the optional string arguments of the callees.
func ptrOf[T any](value T) *T {
	return &value
}
