package rel

import (
	"math"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const (
	poolTimeoutOption = "connectionTimeoutMillis"
	maxPoolTimeout    = 1<<31 - 1
)

func poolTimeoutBudget(input sitefix.Input) (int64, bool) {
	raw, ok := input.Finding.Get("configuredTimeout").(float64)
	if !ok || math.IsNaN(raw) || math.IsInf(raw, 0) || math.Trunc(raw) != raw || raw < 1 || raw > maxPoolTimeout {
		return 0, false
	}
	return int64(raw), true
}

func poolTimeoutFix(input sitefix.Input) *sitefix.Result {
	timeout, ok := poolTimeoutBudget(input)
	if !ok || input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	construction := fixkit.Ancestor(input.Node, ast.IsNewExpression)
	if construction == nil || len(construction.Arguments()) != 1 {
		return nil
	}
	literal := fixkit.EditableOptionsLiteral(construction.Arguments()[0])
	if literal == nil {
		return nil
	}
	props := literal.AsObjectLiteralExpression().Properties.Nodes
	var matching []*ast.Node
	for _, prop := range props {
		if ast.IsSpreadAssignment(prop) || (prop.Name() != nil && ast.IsComputedPropertyName(prop.Name())) {
			return nil
		}
		if name := prop.Name(); name != nil && (ast.IsIdentifier(name) || ast.IsStringLiteralLike(name)) && name.Text() == poolTimeoutOption {
			matching = append(matching, prop)
		}
	}
	timeoutStr := strconv.FormatInt(timeout, 10)
	var edit sitefix.Edit
	if len(matching) > 0 {
		if len(matching) != 1 || !ast.IsPropertyAssignment(matching[0]) {
			return nil
		}
		value := matching[0].Initializer()
		if value == nil || !ast.IsNumericLiteral(value) {
			return nil
		}
		if num, err := strconv.ParseFloat(value.Text(), 64); err != nil || num != 0 {
			return nil
		}
		edit = fixkit.ReplaceNode(source, value, timeoutStr)
	} else {
		trailingTrivia := fixkit.Start(source, literal)
		if len(props) > 0 {
			trailingTrivia = props[len(props)-1].End()
		}
		if fixkit.HasCommentBetween(text, trailingTrivia, literal.End()) {
			return nil
		}
		edit = fixkit.AddProperty(source, literal, poolTimeoutOption+": "+timeoutStr)
	}
	return &sitefix.Result{
		Edits:                     []sitefix.Edit{edit},
		Note:                      "Sets " + poolTimeoutOption + " to " + timeoutStr + " ms. Review the caller\u2019s timeout and error handling.",
		RequiresExplicitSelection: true,
	}
}
