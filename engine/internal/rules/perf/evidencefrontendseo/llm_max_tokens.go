// Port of lib/performance/request/llm-max-tokens.ts.
package evidencefrontendseo

import (
	"encoding/json"
	"math"
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const llmMaxTokensRuleID = "llm-call-without-max-tokens"

// `a.b`, `a['b']` or `(a).b` when the member read is one of `names`.
func memberAccess(expression *ast.Node, names []string) *ast.Node {
	access := sharedmisc.UnwrapExpression(tsx.Unreparse(expression))
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return nil
	}
	name, ok := coresyntaxast.StaticMemberName(access)
	if ok && slices.Contains(names, name) {
		return access
	}
	return nil
}

func outputCapTarget(call *ast.Node) (*ast.Node, string) {
	// parse() and stream() take the same options as create(), on chat.completions, beta.chat.completions and responses.
	callee := memberAccess(call.Expression(), []string{"create", "parse", "stream"})
	if callee == nil {
		return nil, ""
	}
	resource := memberAccess(callee.Expression(), []string{"completions", "responses"})
	if resource == nil {
		return nil, ""
	}
	// The legacy `client.completions` resource takes only `max_tokens`, so the chat remedy would not apply.
	if name, _ := coresyntaxast.StaticMemberName(resource); name == "completions" {
		if memberAccess(resource.Expression(), []string{"chat"}) == nil {
			return nil, ""
		}
		return resource, "max_completion_tokens"
	}
	return resource, "max_output_tokens"
}

func resolvedDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if signature := typeChecker.GetResolvedSignature(node); signature != nil {
		return signature.Declaration()
	}
	return nil
}

func acceptsOutputCap(call *ast.Node, typeChecker *checker.Checker, key string) bool {
	// Check the installed SDK signature. Some chat versions support only the legacy max_tokens key.
	declaration := resolvedDeclaration(call, typeChecker)
	if declaration == nil || !ast.IsFunctionLike(declaration) {
		return false
	}
	modulePath, ok := coresyntaxast.ModulePathOf(declaration)
	if !ok || !strings.HasPrefix(modulePath, "openai/") {
		return false
	}
	parameters := tsx.Parameters(declaration)
	return len(parameters) != 0 && typeChecker.GetPropertyOfType(typeChecker.GetTypeAtLocation(parameters[0]), key) != nil
}

type packageTypeChecker func(node *ast.Node, packages, typeNames []string) bool

var llmPackageCheck = rule.NewKey[packageTypeChecker]("R-perf-evidence-frontend-seo.llmPackageCheck")

func isPackageType(node *ast.Node, packages, typeNames []string, context *rule.Context) bool {
	check := llmPackageCheck.InFile(context, func() packageTypeChecker {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(node, packages, typeNames)
}

func outputBudget(raw json.RawMessage) float64 {
	const maxSafeInteger = 1<<53 - 1
	var budget float64
	if json.Unmarshal(raw, &budget) != nil || budget <= 0 || budget > maxSafeInteger || math.Trunc(budget) != budget {
		return 0
	}
	return budget
}

// LlmMaxTokensCheck is check of llm-max-tokens.ts.
func LlmMaxTokensCheck(call *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return
	}
	options := sharedmisc.UnwrapExpression(tsx.Unreparse(arguments[0]))
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return
	}
	resource, outputCapKey := outputCapTarget(call)
	if resource == nil {
		checkSdkCall(call, options, context)
		return
	}
	if !lacksOutputCap(options, context.Checker, []string{"max_tokens", "max_completion_tokens", "max_output_tokens"}) {
		return
	}
	// The OpenAI resources whose create(), parse() and stream() have an optional output cap. Anthropic's messages.create is
	// absent on purpose: its types require max_tokens, so the call cannot omit it.
	if !isPackageType(resource, []string{"openai"}, []string{"Completions", "Responses"}, context) {
		return
	}
	settings := context.Scan.Policy.RuleOptions(llmMaxTokensRuleID, perf.RelativeFile(context))
	budget := outputBudget(settings["maxOutputTokens"])
	var details *rule.Object
	if budget > 0 && acceptsOutputCap(call, context.Checker, outputCapKey) {
		details = rule.NewObject().Set("configuredOutputBudget", budget).
			Set("outputCapKey", outputCapKey).
			Set("fixSelectionKey", outputCapKey+"="+jskit.NumberToString(budget))
	}
	context.Report(call, llmMaxTokensRuleID,
		"This OpenAI call sets no output token limit, so a long or runaway completion is billed in full and holds the request open. Set `max_completion_tokens` (chat completions) or `max_output_tokens` (responses) to a limit the feature can justify.",
		"", details)
}
