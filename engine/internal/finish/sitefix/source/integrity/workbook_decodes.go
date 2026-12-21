package integrity

import (
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of performance/site-fixes/workbook-decodes.ts and awaitedCall from collections/workbook-decodes.ts.

const cacheType = "{ workbook?: import('exceljs').Workbook }"

var (
	tsFileRe           = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	workbookMutatingRe = jsre.MustCompile(`^(?:add|remove|splice|merge|unmerge|insert|duplicate|commit|destroy|protect|unprotect)`, "")
)

type readerEditsResult struct {
	sheets map[string]bool
	edits  []sitefix.Edit
}

func awaitedCallOf(stmt *ast.Node) *ast.Node {
	var val *ast.Node
	if ast.IsExpressionStatement(stmt) {
		val = stmt.Expression()
	} else if ast.IsVariableStatement(stmt) {
		decls := stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(decls) == 1 {
			val = decls[0].Initializer()
		}
	}
	if val != nil && ast.IsAwaitExpression(val) && ast.IsCallExpression(val.Expression()) && !ast.IsOptionalChain(val.Expression()) {
		return val.Expression()
	}
	return nil
}

func readerOf(call *ast.Node, owner *ast.Node) *ast.Node {
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Expression().Kind != ast.KindThisKeyword {
		return nil
	}
	args := call.Arguments()
	argList := call.ArgumentList()
	if len(args) != 1 || !ast.IsIdentifier(args[0]) || (argList != nil && argList.HasTrailingComma()) {
		return nil
	}
	calledName := call.Expression().Name().Text()
	var method *ast.Node
	for _, member := range owner.AsClassDeclaration().Members.Nodes {
		if ast.IsMethodDeclaration(member) && !ast.IsComputedPropertyName(member.Name()) && member.Name().Text() == calledName {
			method = member
			break
		}
	}
	if method == nil || method.Body() == nil {
		return nil
	}
	params := tsx.Parameters(method)
	if len(params) != 1 {
		return nil
	}
	hasPrivate := false
	if mods := method.Modifiers(); mods != nil {
		for _, mod := range mods.Nodes {
			if mod.Kind == ast.KindPrivateKeyword {
				hasPrivate = true
				break
			}
		}
	}
	if !hasPrivate {
		return nil
	}
	p := params[0].AsParameterDeclaration()
	if !ast.IsIdentifier(p.Name()) || p.Initializer != nil || p.DotDotDotToken != nil || p.QuestionToken != nil {
		return nil
	}
	return method
}

func buildReaderEdits(source *ast.SourceFile, method *ast.Node, cacheName string, text string) *readerEditsResult {
	body := method.Body()
	if body == nil {
		return nil
	}
	block := body
	for _, st := range tsx.Statements(body) {
		if ast.IsTryStatement(st) {
			block = st.AsTryStatement().TryBlock
			break
		}
	}
	param := tsx.Parameters(method)[0]
	paramName := ""
	if ast.IsIdentifier(param.Name()) {
		paramName = param.Name().Text()
	}
	stmts := tsx.Statements(block)
	for idx, stmt := range stmts {
		if !ast.IsVariableStatement(stmt) {
			continue
		}
		decls := stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(decls) != 1 {
			continue
		}
		decl := decls[0]
		created := decl.Initializer()
		if created == nil || !ast.IsNewExpression(created) || len(created.Arguments()) > 0 || !ast.IsIdentifier(decl.Name()) {
			continue
		}
		if !ast.IsPropertyAccessExpression(created.Expression()) || created.Expression().Name().Text() != "Workbook" {
			continue
		}
		ns := created.Expression().Expression()
		if idx == 0 || !ast.IsIdentifier(ns) {
			continue
		}
		imported := stmts[idx-1]
		if !ast.IsVariableStatement(imported) || imported.AsVariableStatement().DeclarationList.Flags&ast.NodeFlagsConst == 0 {
			continue
		}
		impDecls := imported.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(impDecls) == 0 {
			continue
		}
		binding := impDecls[0]
		awaited := binding.Initializer()
		if !ast.IsIdentifier(binding.Name()) || binding.Name().Text() != ns.Text() || awaited == nil || !ast.IsAwaitExpression(awaited) {
			continue
		}
		dynImp := awaited.Expression()
		if !ast.IsCallExpression(dynImp) || dynImp.Expression().Kind != ast.KindImportKeyword {
			continue
		}
		impArgs := dynImp.Arguments()
		if len(impArgs) == 0 || !ast.IsStringLiteralLike(impArgs[0]) || impArgs[0].Text() != "exceljs" {
			continue
		}
		name := decl.Name().Text()
		if idx+1 >= len(stmts) {
			continue
		}
		load := stmts[idx+1]
		if !ast.IsExpressionStatement(load) || !ast.IsAwaitExpression(load.Expression()) {
			continue
		}
		call := load.Expression().Expression()
		if !ast.IsCallExpression(call) || len(call.Arguments()) != 1 || fixkit.TextOf(source, call.Expression()) != name+".xlsx.load" {
			continue
		}
		arg := ast.SkipOuterExpressions(call.Arguments()[0], ast.OEKAll)
		if arg == nil || !ast.IsPropertyAccessExpression(arg) || arg.Name().Text() != "buffer" || fixkit.TextOf(source, arg.Expression()) != paramName {
			continue
		}
		sheets := make(map[string]bool)
		localObjects := make(map[string]bool)
		bad := false
		var visit func(*ast.Node)
		visit = func(node *ast.Node) {
			if bad {
				return
			}
			if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Initializer() != nil && ast.IsObjectLiteralExpression(node.Initializer()) {
				localObjects[node.Name().Text()] = true
			}
			if ast.IsBinaryExpression(node) {
				bin := node.AsBinaryExpression()
				op := bin.OperatorToken.Kind
				if op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment {
					if ast.IsPropertyAccessExpression(bin.Left) || ast.IsElementAccessExpression(bin.Left) {
						if !localObjects[fixkit.TextOf(source, bin.Left.Expression())] {
							bad = true
							return
						}
					}
				}
			}
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
				workbookMutatingRe.Test(node.Expression().Name().Text()) {
				bad = true
				return
			}
			if ast.IsIdentifier(node) && node.Text() == "arguments" {
				bad = true
				return
			}
			if ast.IsIdentifier(node) && node.Text() == name && node != decl.Name() &&
				!(node.Pos() >= load.Pos() && node.End() <= load.End()) {
				access := tsx.Parent(node)
				if access == nil || !ast.IsPropertyAccessExpression(access) || access.Expression() != node ||
					tsx.Parent(access) == nil || !ast.IsCallExpression(tsx.Parent(access)) {
					bad = true
					return
				}
				if access.Name().Text() == "getImage" {
					return
				}
				callArgs := tsx.Parent(access).Arguments()
				if access.Name().Text() != "getWorksheet" || len(callArgs) == 0 || !ast.IsStringLiteral(callArgs[0]) {
					bad = true
					return
				}
				sheets[strings.ToLower(callArgs[0].Text())] = true
			}
			tsx.ForEachChild(node, visit)
		}
		visit(body)
		if bad || len(sheets) == 0 {
			return nil
		}
		indent := fixkit.IndentationAt(text, fixkit.Start(source, load))
		nl := eolOf(text)
		paramStart := fixkit.Start(source, param)
		delim := ", "
		if strings.Contains(text[method.ParameterList().Pos():paramStart], "\n") {
			delim = "," + nl + fixkit.IndentationAt(text, paramStart)
		}
		return &readerEditsResult{
			sheets: sheets,
			edits: []sitefix.Edit{
				{Start: param.End(), End: param.End(), NewText: delim + cacheName + ": " + cacheType + " = {}"},
				fixkit.ReplaceNode(source, created, cacheName+".workbook ?? "+fixkit.TextOf(source, created)),
				fixkit.ReplaceNode(source, load, strings.Join([]string{
					"if (!" + cacheName + ".workbook) {",
					indent + "  " + fixkit.TextOf(source, load),
					indent + "  " + cacheName + ".workbook = " + name + ";",
					indent + "}",
				}, nl)),
			},
		}
	}
	return nil
}

func firstRelatedLoc(finding *jsv.Object) (file string, line int, col int, ok bool) {
	related, ok := finding.Get("related").([]any)
	if !ok || len(related) == 0 {
		return "", 0, 0, false
	}
	obj, ok := related[0].(*jsv.Object)
	if !ok {
		return "", 0, 0, false
	}
	f, fOk := obj.Get("file").(string)
	l, lOk := obj.Int("line")
	c, cOk := obj.Int("column")
	if !fOk || !lOk || !cOk {
		return "", 0, 0, false
	}
	return f, l, c, true
}

func argNameOf(call *ast.Node) string {
	if args := call.Arguments(); len(args) > 0 && ast.IsIdentifier(args[0]) {
		return args[0].Text()
	}
	return ""
}

func shareWorkbook(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	findingFile := input.Finding.Str("file")
	if findingFile == "" || !tsFileRe.Test(input.File.Absolute) {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	later := fixkit.CalleeCall(node)
	relFile, relLine, relCol, ok := firstRelatedLoc(input.Finding)
	if later == nil || !ok {
		return nil
	}
	absRel, err1 := filepath.Abs(relFile)
	absFind, err2 := filepath.Abs(findingFile)
	if err1 != nil || err2 != nil || absRel != absFind {
		return nil
	}
	if relLine < 1 || relLine-1 >= len(input.File.LineStarts) {
		return nil
	}
	offset := sitefix.OffsetAt(input.File, relLine, relCol)
	earlierToken := sitefix.InnermostNodeAt(source, offset)
	earlier := fixkit.CalleeCall(earlierToken)
	if earlier == nil {
		return nil
	}
	firstStmt := fixkit.EnclosingStatement(earlier)
	laterStmt := fixkit.EnclosingStatement(later)
	if firstStmt == nil || laterStmt == nil || tsx.Parent(firstStmt) != tsx.Parent(laterStmt) {
		return nil
	}
	siblings := tsx.Parent(firstStmt)
	if !ast.IsBlock(siblings) {
		return nil
	}
	methodParent := tsx.Parent(siblings)
	if methodParent == nil {
		return nil
	}
	owner := tsx.Parent(methodParent)
	if owner == nil || !ast.IsClassDeclaration(owner) {
		return nil
	}
	cacheName, ok := fixkit.FreshName(source, "workbookCache", nil)
	if !ok {
		return nil
	}
	earlierReader := readerOf(earlier, owner)
	laterReader := readerOf(later, owner)
	if earlierReader == nil || laterReader == nil || earlierReader == laterReader {
		return nil
	}
	if argNameOf(earlier) != argNameOf(later) {
		return nil
	}
	earlierEdits := buildReaderEdits(source, earlierReader, cacheName, text)
	laterEdits := buildReaderEdits(source, laterReader, cacheName, text)
	if earlierEdits == nil || laterEdits == nil {
		return nil
	}
	for sheet := range earlierEdits.sheets {
		if laterEdits.sheets[sheet] {
			return nil
		}
	}
	for _, stmt := range tsx.Statements(siblings) {
		c := awaitedCallOf(stmt)
		if c == nil || c == earlier || c == later || argNameOf(c) != argNameOf(earlier) {
			continue
		}
		if r := readerOf(c, owner); r != nil && buildReaderEdits(source, r, cacheName, text) != nil {
			return nil
		}
	}
	start := fixkit.Start(source, firstStmt)
	indent := fixkit.IndentationAt(text, start)
	if text[fixkit.LineStart(text, start):start] != indent {
		return nil
	}
	edits := []sitefix.Edit{
		{Start: start, End: start, NewText: "const " + cacheName + ": " + cacheType + " = {};" + eolOf(text) + indent},
		{Start: earlier.Arguments()[0].End(), End: earlier.Arguments()[0].End(), NewText: ", " + cacheName},
		{Start: later.Arguments()[0].End(), End: later.Arguments()[0].End(), NewText: ", " + cacheName},
	}
	edits = append(edits, earlierEdits.edits...)
	edits = append(edits, laterEdits.edits...)
	return &sitefix.Result{
		Edits:          edits,
		SeparateEdits:  true,
		RequiresReview: true,
		Note:           "One cache lives for this pair of reads. Check that the upload bytes stay unchanged and that both readers can share worksheet state. Each reader still retries a failed decode inside its existing error handler.",
	}
}
