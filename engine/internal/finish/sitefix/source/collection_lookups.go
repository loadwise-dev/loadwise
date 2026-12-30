package source

// Fixes rebuild-lookup-in-loop, promise-combinator-serial-await and known-reads-awaited-serially.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func rebuildLookupFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	constructed := fixkit.Ancestor(input.Node, ast.IsNewExpression)
	if constructed == nil || nodeStart(source, constructed) != nodeStart(source, input.Node) ||
		!ast.IsIdentifier(constructed.Expression()) {
		return nil
	}
	kind := constructed.Expression().Text()
	if kind != "Map" && kind != "Set" {
		return nil
	}
	if len(constructed.Arguments()) != 1 {
		return nil
	}
	src := skipParenthesesOnly(constructed.Arguments()[0])
	use := tsx.Parent(outerParenthesized(constructed))
	if src == nil || !ast.IsIdentifier(src) || use == nil || !ast.IsPropertyAccessExpression(use) {
		return nil
	}
	lookupName, ok := fixkit.FreshName(source, src.Text()+kind, nil)
	if !ok {
		return nil
	}
	where := hoistPlacement(source, constructed, src.Text())
	if where == nil {
		return nil
	}
	edits := append(where.edits("const "+lookupName+" = "+nodeText(source, constructed)+";"), sitefix.Edit{
		Start:   nodeStart(source, constructed),
		End:     constructed.End(),
		NewText: lookupName,
	})
	return &sitefix.Result{
		Edits: edits,
		Note:  src.Text() + " must not change while the iteration runs; " + lookupName + " is a snapshot taken before it.",
	}
}

func promiseCombinatorFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || len(call.Arguments()) != 1 {
		return nil
	}
	list := call.Arguments()[0]
	if !ast.IsArrayLiteralExpression(list) {
		return nil
	}
	elems := list.AsArrayLiteralExpression().Elements.Nodes
	edits := make([]sitefix.Edit, 0, len(elems))
	var awaitedCalls []*ast.Node
	for _, element := range elems {
		awaited := skipParenthesesOnly(element)
		if awaited == nil || !ast.IsAwaitExpression(awaited) {
			return nil
		}
		start := nodeStart(source, awaited)
		end := nodeStart(source, awaited.Expression())
		// Preserve comments between the keyword and its operand.
		trivia, ok := strings.CutPrefix(source.Text()[start:end], "await")
		if !ok {
			return nil
		}
		awaitedCalls = append(awaitedCalls, awaited)
		edits = append(edits, sitefix.Edit{
			Start:   start,
			End:     end,
			NewText: jskit.TrimStart(trivia),
		})
	}
	settles := ast.IsPropertyAccessExpression(call.Expression()) && propertyName(call.Expression()) == "allSettled"
	needsReview := settles || slices.ContainsFunc(awaitedCalls, func(awaited *ast.Node) bool {
		return looksLikeWrite(source, awaited)
	})
	return &sitefix.Result{
		Edits:          edits,
		Note:           "The calls now start together. Check that none depends on another finishing first, and that an earlier rejection should not stop later calls from running.",
		RequiresReview: needsReview,
	}
}

func knownReadsFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	awaited := fixkit.Ancestor(input.Node, ast.IsAwaitExpression)
	if awaited == nil {
		return nil
	}
	decl := tsx.Parent(awaited)
	if decl == nil || !ast.IsVariableDeclaration(decl) || !ast.IsIdentifier(decl.Name()) {
		return nil
	}
	declList := tsx.Parent(decl)
	if declList == nil {
		return nil
	}
	stmt := tsx.Parent(declList)
	if stmt == nil || !ast.IsVariableStatement(stmt) {
		return nil
	}
	block := tsx.Parent(stmt)
	if block == nil || (!ast.IsBlock(block) && !ast.IsSourceFile(block)) {
		return nil
	}
	stmts := tsx.Statements(block)
	index := slices.Index(stmts, stmt)
	if index <= 0 {
		return nil
	}
	previous := stmts[index-1]
	if previous == nil || !ast.IsVariableStatement(previous) {
		return nil
	}
	prevList := previous.AsVariableStatement().DeclarationList
	currList := stmt.AsVariableStatement().DeclarationList
	prevDecls := prevList.AsVariableDeclarationList().Declarations.Nodes
	currDecls := currList.AsVariableDeclarationList().Declarations.Nodes
	if previous.Modifiers() != nil || stmt.Modifiers() != nil ||
		len(prevDecls) != 1 || len(currDecls) != 1 ||
		(prevList.Flags&ast.NodeFlagsConst) == 0 || (currList.Flags&ast.NodeFlagsConst) == 0 {
		return nil
	}
	first := prevDecls[0]
	if !ast.IsIdentifier(first.Name()) || tsx.DeclaredType(first) != nil || tsx.DeclaredType(decl) != nil ||
		first.Initializer() == nil || !ast.IsAwaitExpression(first.Initializer()) {
		return nil
	}
	if jskit.Trim(source.Text()[previous.End():nodeStart(source, stmt)]) != "" {
		return nil
	}
	if mentionsName(awaited.Expression(), first.Name().Text()) ||
		fixkit.HasCommentBetween(source.Text(), nodeStart(source, previous), stmt.End()) ||
		fixkit.BindingConflict(stmt, "Promise", nil) {
		return nil
	}
	names := first.Name().Text() + ", " + decl.Name().Text()
	calls := nodeText(source, first.Initializer().Expression()) + ", " + nodeText(source, awaited.Expression())
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   nodeStart(source, previous),
			End:     stmt.End(),
			NewText: "const [" + names + "] = await Promise.all([" + calls + "]);",
		}},
		Note: "Both reads start together; if the first rejects, the second still runs to completion.",
	}
}
