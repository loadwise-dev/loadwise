// Port of lib/performance/request/llm-sdk-calls.ts.
package evidencefrontendseo

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The output-cap checks for LLM SDKs other than OpenAI. The call-site name only filters cheaply; the
// package that declares the resolved signature decides, and only when the installed types declare the
// cap key, so the message names a key the project can set.
const llmSdkCallsRuleID = "llm-call-without-max-tokens"

type sdkCall struct {
	packageName string
	label       string
	// The function or method names, or the class names for constructors.
	names []string
	// The class that declares the method, when the method name alone is too common.
	owners []string
	// Keys that cap the output, in the order the message prefers; the first one the types declare is named.
	capKeys []string
	// The options member that holds the cap (`config` for @google/genai).
	nestedIn string
	// Options members that can carry a cap or a default under another name.
	indirectKeys []string
	// Whether the `model` option can bring a default cap with it (Vercel AI middleware).
	modelMayCarryCap bool
}

func sdkCalls() []sdkCall {
	return []sdkCall{
		{
			packageName: "ai", label: "Vercel AI SDK",
			names: []string{"generateText", "streamText", "generateObject", "streamObject"},
			// v5 renamed maxTokens to maxOutputTokens; the installed types decide which one the message names.
			capKeys:          []string{"maxOutputTokens", "maxTokens"},
			indirectKeys:     []string{"providerOptions", "providerMetadata"},
			modelMayCarryCap: true,
		},
		{
			packageName: "@google/genai", label: "Google GenAI",
			names: []string{"generateContent", "generateContentStream"}, owners: []string{"Models"},
			capKeys: []string{"maxOutputTokens"}, nestedIn: "config",
		},
		{
			packageName: "@mistralai/mistralai", label: "Mistral", names: []string{"complete", "stream"},
			owners: []string{"Chat"}, capKeys: []string{"maxTokens"},
		},
		{packageName: "cohere-ai", label: "Cohere", names: []string{"chat", "chatStream"}, capKeys: []string{"maxTokens"}},
	}
}

// LangChain chat models take the cap in the constructor. ChatAnthropic is left out: it defaults to a cap.
func langChainModels() []sdkCall {
	return []sdkCall{
		{
			packageName: "@langchain/openai", label: "LangChain ChatOpenAI", names: []string{"ChatOpenAI"},
			capKeys: []string{"maxTokens", "maxCompletionTokens"}, indirectKeys: []string{"modelKwargs"},
		},
		{
			packageName: "@langchain/google-genai", label: "LangChain ChatGoogleGenerativeAI",
			names: []string{"ChatGoogleGenerativeAI"}, capKeys: []string{"maxOutputTokens"},
		},
		{
			packageName: "@langchain/mistralai", label: "LangChain ChatMistralAI", names: []string{"ChatMistralAI"},
			capKeys: []string{"maxTokens"}, indirectKeys: []string{"modelKwargs"},
		},
	}
}

var capLikeKey = jsre.MustCompile(`^max.*tokens$`, "i")

var sdkMethods = rule.NewKey[[]sdkCall]("R-perf-evidence-frontend-seo.sdkMethods")
var langChainClasses = rule.NewKey[[]sdkCall]("R-perf-evidence-frontend-seo.langChainClasses")

func hasSdkName(calls []sdkCall, name string) bool {
	for _, sdk := range calls {
		if slices.Contains(sdk.names, name) {
			return true
		}
	}
	return false
}

// `undefined` and `void 0` are dropped on serialization and `null` is the API's "no limit", so none
// caps the output. Unlike staticFalsy, `0`, `false` and the empty string count as set: they are sent and rejected.
func isUnsetValue(property *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAssignment(property) {
		return false
	}
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
	return value.Kind == ast.KindNullKeyword || ast.IsVoidExpression(value) ||
		coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker)
}

// True when every output cap is known to be absent or unset where the last write decides. A spread
// of a non-literal or a dynamic computed key may carry the cap from elsewhere, so those calls stay quiet.
func lacksOutputCap(options *ast.Node, typeChecker *checker.Checker, keys []string) bool {
	for _, key := range keys {
		property, unknown := coresyntaxast.EffectiveProperty(options, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if unknown || (property != nil && !isUnsetValue(property, typeChecker)) {
			return false
		}
	}
	return true
}

func packageOf(modulePath string) string {
	scope, rest, found := strings.Cut(modulePath, "/")
	if !strings.HasPrefix(scope, "@") {
		return scope
	}
	if !found {
		return scope + "/undefined"
	}
	name, _, _ := strings.Cut(rest, "/")
	return scope + "/" + name
}

func calleeName(expression *ast.Node) string {
	callee := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	name, _ := coresyntaxast.StaticMemberName(callee)
	return name
}

// The declared name: `generateContent: (params) => ...` declares a function type under a property.
func declaredName(declaration *ast.Node) string {
	parent := tsx.Parent(declaration)
	var named *ast.Node
	switch {
	case ast.IsFunctionDeclaration(declaration), ast.IsMethodDeclaration(declaration), ast.IsMethodSignatureDeclaration(declaration):
		named = declaration
	case ast.IsFunctionTypeNode(declaration) && (ast.IsPropertyDeclaration(parent) || ast.IsPropertySignatureDeclaration(parent)):
		named = parent
	}
	if named == nil || named.Name() == nil {
		return ""
	}
	name, _ := coresyntaxast.StaticPropertyName(named.Name(), nil)
	return name
}

func ownerName(declaration *ast.Node) string {
	owner := tsx.FindAncestor(tsx.Parent(declaration), func(node *ast.Node) bool {
		return ast.IsClassLike(node) || ast.IsInterfaceDeclaration(node)
	})
	if owner == nil || owner.Name() == nil {
		return ""
	}
	return owner.Name().Text()
}

// Optional parameters and members are contextually typed `T | undefined`.
func contextualType(node *ast.Node, typeChecker *checker.Checker) *checker.Type {
	typ := typeChecker.GetContextualType(node, checker.ContextFlagsNone)
	if typ == nil {
		return nil
	}
	return typeChecker.GetNonNullableType(typ)
}

func propertyType(typ *checker.Type, key string, typeChecker *checker.Checker) *checker.Type {
	if typ == nil {
		return nil
	}
	property := typeChecker.GetPropertyOfType(typ, key)
	if property == nil || property.ValueDeclaration == nil {
		return nil
	}
	return typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(property.ValueDeclaration))
}

// The cap keys the options type declares, in the library's preferred order.
func declaredCapKeys(typ *checker.Type, sdk *sdkCall, typeChecker *checker.Checker) []string {
	var keys []string
	if typ != nil {
		for _, key := range sdk.capKeys {
			if typeChecker.GetPropertyOfType(typ, key) != nil {
				keys = append(keys, key)
			}
		}
	}
	return keys
}

const primitiveFlags = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike |
	checker.TypeFlagsBigIntLike | checker.TypeFlagsEnumLike | checker.TypeFlagsNull | checker.TypeFlagsUndefined

// A value of primitive type cannot carry a nested cap; an object, `any` or `unknown` value can.
func isPrimitiveValue(expression *ast.Node, typeChecker *checker.Checker) bool {
	typ := typeChecker.GetTypeAtLocation(expression)
	members := []*checker.Type{typ}
	if typ.IsUnion() {
		members = typ.Types()
	}
	for _, member := range members {
		if member.Flags()&primitiveFlags == 0 {
			return false
		}
	}
	return len(members) > 0
}

// True when `expression` is an object literal tree with no cap-like key whose other values are primitive,
// so it cannot set the cap.
func provablyCapFree(expression *ast.Node, typeChecker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return false
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok || capLikeKey.Test(name) {
			return false
		}
		initializer := property.Name()
		if ast.IsPropertyAssignment(property) {
			initializer = sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		}
		if ast.IsObjectLiteralExpression(initializer) {
			if !provablyCapFree(initializer, typeChecker) {
				return false
			}
		} else if !isPrimitiveValue(initializer, typeChecker) {
			return false
		}
	}
	return true
}

func indirectKeysAreCapFree(options *ast.Node, keys []string, typeChecker *checker.Checker) bool {
	for _, key := range keys {
		property, unknown := coresyntaxast.EffectiveProperty(options, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if unknown || (property != nil && (!ast.IsPropertyAssignment(property) || !provablyCapFree(property.Initializer(), typeChecker))) {
			return false
		}
	}
	return true
}

// A model id string or a provider factory call such as `openai('gpt-4o')` brings no default cap.
// `wrapLanguageModel` and middleware can, and so can anything this check cannot see into.
func isPlainModel(expression *ast.Node, typeChecker *checker.Checker, followConst bool) bool {
	model := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if ast.IsStringLiteralLike(model) {
		return true
	}
	if followConst && ast.IsIdentifier(model) {
		initializer := sharedmisc.ConstInitializer(model, typeChecker)
		return initializer != nil && isPlainModel(initializer, typeChecker, false)
	}
	if !ast.IsCallExpression(model) {
		return false
	}
	declaration := resolvedDeclaration(model, typeChecker)
	if declaration == nil {
		return false
	}
	modulePath, ok := coresyntaxast.ModulePathOf(declaration)
	return ok && strings.HasPrefix(modulePath, "@ai-sdk/")
}

func hasPlainModel(options *ast.Node, typeChecker *checker.Checker) bool {
	property, unknown := coresyntaxast.EffectiveProperty(options, "model", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return false
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return isPlainModel(property.Name(), typeChecker, true)
	}
	return ast.IsPropertyAssignment(property) && isPlainModel(property.Initializer(), typeChecker, true)
}

// The options literal that holds the cap, or false when it cannot be read. A nil holder with true means the
// nested member is absent, so nothing sets the cap.
func capHolder(options *ast.Node, sdk *sdkCall) (*ast.Node, bool) {
	if sdk.nestedIn == "" {
		return options, true
	}
	property, unknown := coresyntaxast.EffectiveProperty(options, sdk.nestedIn, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil {
		return nil, !unknown
	}
	if unknown || !ast.IsPropertyAssignment(property) {
		return nil, false
	}
	nested := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
	if !ast.IsObjectLiteralExpression(nested) {
		return nil, false
	}
	return nested, true
}

// The key to name in the report, or an empty string when the call may set a cap or the types do not
// accept one.
func missingCapKey(options *ast.Node, sdk *sdkCall, typeChecker *checker.Checker) string {
	if sdk.indirectKeys != nil && !indirectKeysAreCapFree(options, sdk.indirectKeys, typeChecker) {
		return ""
	}
	if sdk.modelMayCarryCap && !hasPlainModel(options, typeChecker) {
		return ""
	}
	holder, known := capHolder(options, sdk)
	if !known || (holder != nil && !lacksOutputCap(holder, typeChecker, sdk.capKeys)) {
		return ""
	}
	optionsType := contextualType(options, typeChecker)
	capType := optionsType
	if sdk.nestedIn != "" {
		if holder != nil {
			capType = contextualType(holder, typeChecker)
		} else {
			capType = propertyType(optionsType, sdk.nestedIn, typeChecker)
		}
	}
	keys := declaredCapKeys(capType, sdk, typeChecker)
	if len(keys) == 0 {
		return ""
	}
	if sdk.nestedIn != "" {
		return sdk.nestedIn + "." + keys[0]
	}
	return keys[0]
}

func report(node *ast.Node, sdk *sdkCall, key string, context *rule.Context) {
	context.Report(node, llmSdkCallsRuleID,
		"This "+sdk.label+" call sets no output token limit, so a long or runaway completion is billed in full and holds the request open. Set `"+key+"` to a limit the feature can justify.",
		"", nil)
}

func sdkOf(declaration *ast.Node, calls []sdkCall) *sdkCall {
	if declaration == nil {
		return nil
	}
	modulePath, _ := coresyntaxast.ModulePathOf(declaration)
	name := declaredName(declaration)
	if modulePath == "" || name == "" {
		return nil
	}
	packageName := packageOf(modulePath)
	for i := range calls {
		sdk := &calls[i]
		if sdk.packageName == packageName && slices.Contains(sdk.names, name) &&
			(sdk.owners == nil || slices.Contains(sdk.owners, ownerName(declaration))) {
			return sdk
		}
	}
	return nil
}

func checkSdkCall(call *ast.Node, options *ast.Node, context *rule.Context) {
	name := calleeName(call.Expression())
	calls := sdkMethods.InProgram(context.Program, sdkCalls)
	if name == "" || !hasSdkName(calls, name) {
		return
	}
	sdk := sdkOf(resolvedDeclaration(call, context.Checker), calls)
	if sdk == nil {
		return
	}
	if key := missingCapKey(options, sdk, context.Checker); key != "" {
		report(call, sdk, key, context)
	}
}

// `new ChatOpenAI()` passes no options, so the first cap key the constructor declares is missing.
func constructorCapKey(node *ast.Node, sdk *sdkCall, typeChecker *checker.Checker) string {
	declaration := resolvedDeclaration(node, typeChecker)
	if declaration == nil || !ast.IsFunctionLike(declaration) {
		return ""
	}
	parameters := tsx.Parameters(declaration)
	if len(parameters) == 0 {
		return ""
	}
	keys := declaredCapKeys(typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(parameters[0])), sdk, typeChecker)
	if len(keys) == 0 {
		return ""
	}
	return keys[0]
}

// CheckLangChainModel is checkLangChainModel.
func CheckLangChainModel(node *ast.Node, context *rule.Context) {
	name := calleeName(node.Expression())
	models := langChainClasses.InProgram(context.Program, langChainModels)
	if name == "" || !hasSdkName(models, name) {
		return
	}
	var options *ast.Node
	if arguments := tsx.Arguments(node); len(arguments) != 0 {
		options = sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	}
	if options != nil && !ast.IsObjectLiteralExpression(options) {
		return
	}
	// The constructed type decides, so a subclass declared elsewhere or a local look-alike stays quiet.
	for i := range models {
		sdk := &models[i]
		if !isPackageType(node, []string{sdk.packageName}, sdk.names, context) {
			continue
		}
		var key string
		if options != nil {
			key = missingCapKey(options, sdk, context.Checker)
		} else {
			key = constructorCapKey(node, sdk, context.Checker)
		}
		if key != "" {
			report(node, sdk, key, context)
		}
		return
	}
}
