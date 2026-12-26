package smallfixes

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	uploadLimitName          = "MAX_UPLOAD_FILE_SIZE_BYTES"
	defaultUploadLimitExpr   = "10 * 1024 * 1024"
	uploadSizeLimitProperty  = "fileSize: " + uploadLimitName
	uploadLimitsOptionString = "limits: { " + uploadSizeLimitProperty + " }"
)

var leadingDirectiveRe = jsre.MustCompile("^(?:\\uFEFF)?(?:#![^\\r\\n]*(?:\\r\\n|\\n|\\r))?", "")

func limitDeclarationFor(raw any) string {
	value := defaultUploadLimitExpr
	if num, ok := raw.(float64); ok && !math.IsNaN(num) && !math.IsInf(num, 0) && math.Trunc(num) == num && num >= 1 {
		value = jskit.NumberToString(num)
	}
	return "const " + uploadLimitName + " = " + value + ";"
}

func canReplaceUnset(initializer *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(initializer)
	if value == nil {
		return false
	}
	if !ast.IsVoidExpression(value) {
		return true
	}
	return ast.IsNumericLiteral(sharedmisc.UnwrapExpression(value.Expression()))
}

func uploadLimitEdit(input sitefix.Input) (sitefix.Edit, bool) {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return sitefix.Edit{}, false
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil {
		return sitefix.Edit{}, false
	}
	index, ok := input.Finding.Int("uploadOptionsIndex")
	if !ok {
		return sitefix.Edit{}, false
	}
	args := call.Arguments()
	if index >= len(args) {
		if len(args) != index {
			return sitefix.Edit{}, false
		}
		if index == 0 {
			pos := call.ArgumentList().Pos()
			return sitefix.Edit{Start: pos, End: pos, NewText: "{ " + uploadLimitsOptionString + " }"}, true
		}
		last := args[index-1]
		return sitefix.Edit{Start: last.End(), End: last.End(), NewText: ", { " + uploadLimitsOptionString + " }"}, true
	}
	literal := sharedmisc.UnwrapExpression(args[index])
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return sitefix.Edit{}, false
	}
	existing, unknown := coresyntaxast.EffectiveProperty(literal, "limits", nil, 0)
	if unknown {
		return sitefix.Edit{}, false
	}
	if existing == nil {
		return fixkit.AddProperty(source, literal, uploadLimitsOptionString), true
	}
	if !ast.IsPropertyAssignment(existing) {
		return sitefix.Edit{}, false
	}
	limitsLiteral := sharedmisc.UnwrapExpression(existing.Initializer())
	if limitsLiteral == nil || !ast.IsObjectLiteralExpression(limitsLiteral) {
		if canReplaceUnset(existing.Initializer()) {
			return fixkit.ReplaceNode(source, existing.Initializer(), "{ "+uploadSizeLimitProperty+" }"), true
		}
		return sitefix.Edit{}, false
	}
	fileSize, fsUnknown := coresyntaxast.EffectiveProperty(limitsLiteral, "fileSize", nil, 0)
	if fsUnknown {
		return sitefix.Edit{}, false
	}
	if fileSize == nil {
		return fixkit.AddProperty(source, limitsLiteral, uploadSizeLimitProperty), true
	}
	if !ast.IsPropertyAssignment(fileSize) || !canReplaceUnset(fileSize.Initializer()) {
		return sitefix.Edit{}, false
	}
	return fixkit.ReplaceNode(source, fileSize.Initializer(), uploadLimitName), true
}

func limitDeclarationEdit(source *ast.SourceFile, text string, decl string) (sitefix.Edit, bool) {
	newline := "\n"
	if strings.Contains(text, "\r\n") {
		newline = "\r\n"
	}
	stmts := tsx.Statements(source.AsNode())
	header := len(stmts)
	for i, stmt := range stmts {
		if !ast.IsExpressionStatement(stmt) || !ast.IsStringLiteral(stmt.Expression()) {
			header = i
			break
		}
	}
	index := header
	for index < len(stmts) {
		stmt := stmts[index]
		if !ast.IsImportDeclaration(stmt) && !ast.IsImportEqualsDeclaration(stmt) {
			break
		}
		index++
	}
	if index > 0 {
		pos := stmts[index-1].End()
		return sitefix.Edit{Start: pos, End: pos, NewText: newline + newline + decl}, true
	}
	pos := 0
	if match := leadingDirectiveRe.Exec(text); match != nil {
		pos = match.End()
	}
	if len(stmts) == 0 || jskit.Trim(text[pos:fixkit.Start(source, stmts[0])]) != "" {
		return sitefix.Edit{}, false
	}
	return sitefix.Edit{Start: pos, End: pos, NewText: decl + newline + newline}, true
}

func uploadLimitFix(input sitefix.Input) *sitefix.Result {
	if input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	if fixkit.NameTaken(source, uploadLimitName) {
		return nil
	}
	edit, ok := uploadLimitEdit(input)
	if !ok {
		return nil
	}
	decl, ok := limitDeclarationEdit(source, input.File.Text, limitDeclarationFor(input.Finding.Get("uploadMaxBytes")))
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits:                     []sitefix.Edit{edit, decl},
		RequiresReview:            true,
		RequiresExplicitSelection: true,
		SeparateEdits:             true,
		Note:                      uploadLimitName + " is a starting value, not a recommendation. Choose the limit against a real upload (a workbook with embedded images can be larger) and check the gateway request limit. Preserve any inherited Multer limits when setting route options.",
	}
}
