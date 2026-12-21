package maint

import (
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const controlFlowRuleID = "deep-control-flow"

// nestingCandidate is a way to lower the nesting: a plain rewrite, or an extraction that names the new function and
// checks its types.
type nestingCandidate struct {
	edits      []sitefix.Edit
	name       string
	unordered  bool
	typeChecks func() bool
}

// extractionStatements are the statements from deepest up to the function body, loops first, each group smallest
// first.
func extractionStatements(deepest *ast.Node, fn *ast.Node) []*ast.Node {
	var statements []*ast.Node
	for node := deepest; node != nil && node != fn.Body(); node = parent(node) {
		if ast.IsStatement(node) && parent(node) != nil && parent(node).Kind == ast.KindBlock {
			statements = append(statements, node)
		}
	}
	text := sourceOf(deepest).Text()
	lines := func(statement *ast.Node) int {
		return strings.Count(slice(text, start(statement), statement.End()), "\n") + 1
	}
	loop := func(statement *ast.Node) int {
		if ast.IsIterationStatement(statement, false) {
			return 1
		}
		return 0
	}
	sort.SliceStable(statements, func(left, right int) bool {
		if order := loop(statements[right]) - loop(statements[left]); order != 0 {
			return order < 0
		}
		return lines(statements[left]) < lines(statements[right])
	})
	return statements
}

func (r *run) deepControlFlow(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	file, offset := input.File, input.Offset
	deepest := input.Node
	for deepest != nil && start(deepest) == offset && !ast.IsStatement(deepest) && deepest.Kind != ast.KindCatchClause {
		deepest = parent(deepest)
	}
	if deepest == nil || start(deepest) != offset {
		return nil
	}
	owner := parent(deepest)
	for owner != nil && !functionWithBody(owner) {
		owner = parent(owner)
	}
	if owner == nil {
		return nil
	}
	fn := owner
	var candidates []func() *nestingCandidate
	if rewrite := smallest(r.nestingEdits(deepest), file.Source.Text()); rewrite != nil {
		edit := *rewrite
		candidates = append(candidates, func() *nestingCandidate { return &nestingCandidate{edits: []sitefix.Edit{edit}} })
	}
	for _, statement := range extractionStatements(deepest, fn) {
		candidates = append(candidates, func() *nestingCandidate {
			draft := r.extractionDraft(statement, fn, file)
			if draft == nil {
				return nil
			}
			return &nestingCandidate{edits: draft.edits, name: draft.name, unordered: draft.unordered, typeChecks: draft.typeChecks}
		})
	}
	var lowered *nestingCandidate
	for _, next := range candidates {
		candidate := next()
		if candidate == nil {
			continue
		}
		measured := r.measuredEdits(file, fn, controlFlowRuleID, candidate.edits)
		if !measured.contained || measured.after >= measured.before || (measured.after > 0 && lowered != nil) {
			continue
		}
		if candidate.typeChecks != nil && !candidate.typeChecks() {
			continue
		}
		if measured.after == 0 {
			return nestingResult(candidate)
		}
		if lowered == nil {
			lowered = candidate
		}
	}
	if lowered != nil {
		result := nestingResult(lowered)
		result.OmitWhyComment = true
		return result
	}
	return nil
}

func nestingResult(candidate *nestingCandidate) *sitefix.Result {
	if candidate.unordered {
		panic(undecidedTypeOrder{})
	}
	if candidate.name == "" {
		return &sitefix.Result{Edits: candidate.edits}
	}
	return &sitefix.Result{
		Edits:          candidate.edits,
		RequiresReview: true,
		Note:           "Moves the innermost levels into " + candidate.name + ", called in their place.",
	}
}
