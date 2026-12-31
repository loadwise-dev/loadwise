package maint

import (
	"sort"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// minExtractedLines: a shorter statement gains nothing from a name of its own.
const minExtractedLines = 3

type editGroup struct {
	first, last int
	edits       []sitefix.Edit
}

// fitsHunks: site-fix would print every hunk of the edits within its line limit.
func fitsHunks(source *ast.SourceFile, edits []sitefix.Edit) bool {
	text := source.Text()
	row := func(offset int) int { return tsx.ECMALine(source, offset) }
	sorted := append([]sitefix.Edit(nil), edits...)
	sort.SliceStable(sorted, func(left, right int) bool { return sorted[left].Start < sorted[right].Start })
	var groups []*editGroup
	for _, edit := range sorted {
		first := row(edit.Start)
		last := row(max(edit.Start, edit.End-1))
		if len(groups) > 0 && first-groups[len(groups)-1].last <= hunkJoinDistance {
			group := groups[len(groups)-1]
			group.edits = append(group.edits, edit)
			group.last = max(group.last, last)
		} else {
			groups = append(groups, &editGroup{first: first, last: last, edits: []sitefix.Edit{edit}})
		}
	}
	lineMap := source.ECMALineMap()
	for _, group := range groups {
		groupStart := int(lineMap[group.first])
		before := slice(text, groupStart, lineEnd(text, int(lineMap[group.last])))
		shifted := make([]sitefix.Edit, len(group.edits))
		for index, edit := range group.edits {
			shifted[index] = sitefix.Edit{Start: edit.Start - groupStart, End: edit.End - groupStart, NewText: edit.NewText}
		}
		after := sitefix.ApplyEdits(before, shifted)
		if strings.Count(before, "\n")+1 > maxHunkLines || strings.Count(after, "\n")+1 > maxHunkLines {
			return false
		}
	}
	return true
}

// nodeAt is innermostNodeAt without visiting subtrees that end before the offset.
func nodeAt(source *ast.SourceFile, offset int) *ast.Node {
	var found *ast.Node
	var descend func(node *ast.Node)
	descend = func(node *ast.Node) {
		if tsx.Start(source, node) > offset || offset >= node.End() {
			return
		}
		found = node
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
			if child.Pos() > offset || offset >= child.End() {
				return false
			}
			descend(child)
			return true
		})
	}
	descend(source.AsNode())
	return found
}

// ownerStart is where the function a finding belongs to starts: the one it names, or the one whose body holds the
// reported statement; -1 for none.
func ownerStart(source *ast.SourceFile, finding *rule.Finding) int {
	offset, ok := positionOfLineAndCharacter(source, finding.Int("line")-1, finding.Int("column")-1)
	if !ok {
		return -1
	}
	node := nodeAt(source, offset)
	if node == nil {
		return -1
	}
	if named := flaggedFunction(node); named != nil {
		return tsx.Start(source, named)
	}
	for current := parent(node); current != nil; current = parent(current) {
		if functionWithBody(current) {
			return tsx.Start(source, current)
		}
	}
	return -1
}

var firstNumber = regexp.MustCompile(`\d+`)

// measuredFinding is a function finding with the start of its function.
type measuredFinding struct {
	ruleID  string
	message string
	owner   int
}

func analyzedFunctions(source *ast.SourceFile) []measuredFinding {
	findings := architecturequalitydata.AnalyzeFunctions(source, source.FileName(), nil)
	measured := make([]measuredFinding, 0, len(findings))
	for _, finding := range findings {
		ruleID := finding.String("ruleId")
		if ruleID != "deep-control-flow" && ruleID != "high-branch-complexity" {
			continue
		}
		measured = append(measured, measuredFinding{ruleID: ruleID, message: finding.String("message"), owner: ownerStart(source, finding)})
	}
	return measured
}

// measure is the value the checker reports for ruleID on the function starting at functionStart (0 when under the
// threshold), and how many other functions in the file the rule reports.
func measure(findings []measuredFinding, functionStart int, ruleID string) (value int, others int) {
	for _, finding := range findings {
		if finding.ruleID != ruleID {
			continue
		}
		if finding.owner == functionStart {
			value, _ = strconv.Atoi(firstNumber.FindString(finding.message))
		} else {
			others++
		}
	}
	return value, others
}

type measuredEdits struct {
	before, after int
	contained     bool
}

// measuredEdits re-runs the checker on the rewritten file; the original file's findings are measured once.
func (r *run) measuredEdits(file *sitefix.File, fn *ast.Node, ruleID string, edits []sitefix.Edit) measuredEdits {
	source := file.Source
	functionStart := start(fn)
	state := r.fileState(source)
	if state.functions == nil {
		state.functions = analyzedFunctions(source)
	}
	before, beforeOthers := measure(state.functions, functionStart, ruleID)
	rewritten := state.parseRewritten(file, sitefix.ApplyEdits(source.Text(), edits))
	after, afterOthers := measure(analyzedFunctions(rewritten), functionStart, ruleID)
	return measuredEdits{before: before, after: after, contained: afterOthers <= beforeOthers}
}

// ownStatements are the statements of fn that run as part of its own body, outermost first.
func ownStatements(fn *ast.Node) []*ast.Node {
	var statements []*ast.Node
	body := fn.Body()
	forOwnNodes(body, func(node *ast.Node) bool {
		if node != body && functionWithBody(node) {
			return false
		}
		if ast.IsStatement(node) && parent(node) != nil && parent(node).Kind == ast.KindBlock && parent(node) != node {
			statements = append(statements, node)
		}
		return true
	})
	return statements
}

// decisionCount is the decisions the checker counts inside the statement for its own function.
func decisionCount(statement *ast.Node) int {
	count := 0
	forOwnNodes(statement, func(node *ast.Node) bool {
		if node != statement && functionWithBody(node) {
			return false
		}
		if node.Kind == ast.KindIfStatement || ast.IsIterationStatement(node, false) || node.Kind == ast.KindSwitchStatement ||
			node.Kind == ast.KindCatchClause || node.Kind == ast.KindConditionalExpression {
			count++
		}
		return true
	})
	return count
}
