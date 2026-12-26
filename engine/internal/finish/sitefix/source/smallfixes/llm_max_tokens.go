package smallfixes

import (
	"math"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// maxSafeInteger is Number.MAX_SAFE_INTEGER.
const maxSafeInteger = 1<<53 - 1

func previewOutputBudget(input sitefix.Input) (budget int64, key string, ok bool) {
	raw, isNum := input.Finding.Get("configuredOutputBudget").(float64)
	k, isStr := input.Finding.Get("outputCapKey").(string)
	if !isNum || !isStr || math.Trunc(raw) != raw || raw < 1 || raw > maxSafeInteger {
		return 0, "", false
	}
	if k != "max_completion_tokens" && k != "max_output_tokens" {
		return 0, "", false
	}
	return int64(raw), k, true
}

func memberAccessNamed(expr *ast.Node, names ...string) *ast.Node {
	access := sharedmisc.UnwrapExpression(expr)
	if access == nil || (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) {
		return nil
	}
	name := ""
	if ast.IsPropertyAccessExpression(access) {
		name = access.Name().Text()
	} else {
		arg := sharedmisc.UnwrapExpression(access.AsElementAccessExpression().ArgumentExpression)
		if arg != nil && ast.IsStringLiteralLike(arg) {
			name = arg.Text()
		}
	}
	for _, want := range names {
		if name == want {
			return access
		}
	}
	return nil
}

func outputCapKeyOf(call *ast.Node) string {
	callee := memberAccessNamed(call.Expression(), "create", "parse", "stream")
	if callee == nil {
		return ""
	}
	resource := memberAccessNamed(callee.Expression(), "completions", "responses")
	if resource == nil {
		return ""
	}
	isChat := false
	if ast.IsPropertyAccessExpression(resource) {
		isChat = resource.Name().Text() == "completions"
	} else {
		arg := sharedmisc.UnwrapExpression(resource.AsElementAccessExpression().ArgumentExpression)
		isChat = arg != nil && ast.IsStringLiteralLike(arg) && arg.Text() == "completions"
	}
	if isChat && memberAccessNamed(resource.Expression(), "chat") == nil {
		return ""
	}
	if isChat {
		return "max_completion_tokens"
	}
	return "max_output_tokens"
}

func findOutputCapCall(source *ast.SourceFile, node *ast.Node, offset int, key string) *ast.Node {
	var match *ast.Node
	for call := fixkit.Ancestor(node, ast.IsCallExpression); call != nil; call = fixkit.Ancestor(tsx.Parent(call), ast.IsCallExpression) {
		start := fixkit.Start(source, call)
		if start < offset {
			break
		}
		if start != offset || outputCapKeyOf(call) != key {
			continue
		}
		if match != nil {
			return nil
		}
		match = call
	}
	return match
}

func llmMaxTokensFix(input sitefix.Input) *sitefix.Result {
	budget, key, ok := previewOutputBudget(input)
	if !ok || input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	line, lineOK := input.Finding.Int("line")
	col, colOK := input.Finding.Int("column")
	if !lineOK || !colOK || line < 1 || line > len(input.File.LineStarts) {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	offset := sitefix.OffsetAt(input.File, line, col)
	call := findOutputCapCall(source, input.Node, offset, key)
	if call == nil || len(call.Arguments()) == 0 {
		return nil
	}
	options := fixkit.EditableOptionsLiteral(call.Arguments()[0])
	if options == nil {
		return nil
	}
	props := options.AsObjectLiteralExpression().Properties.Nodes
	for _, prop := range props {
		if ast.IsSpreadAssignment(prop) || (prop.Name() != nil && ast.IsComputedPropertyName(prop.Name())) {
			return nil
		}
	}
	opts := &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}
	for _, capKey := range []string{"max_tokens", "max_completion_tokens", "max_output_tokens"} {
		prop, unknown := coresyntaxast.EffectiveProperty(options, capKey, opts, 0)
		if prop != nil || unknown {
			return nil
		}
	}
	trailingTrivia := fixkit.Start(source, options)
	if len(props) > 0 {
		trailingTrivia = props[len(props)-1].End()
	}
	if fixkit.HasCommentBetween(text, trailingTrivia, options.End()) {
		return nil
	}
	budgetStr := strconv.FormatInt(budget, 10)
	return &sitefix.Result{
		Edits:                     []sitefix.Edit{fixkit.AddProperty(source, options, key+": "+budgetStr)},
		Note:                      "Sets " + key + " to " + budgetStr + " tokens. Review the feature\u2019s truncation behavior before applying it.",
		RequiresExplicitSelection: true,
	}
}
