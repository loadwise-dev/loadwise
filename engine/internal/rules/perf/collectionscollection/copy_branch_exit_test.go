package collectionscollection

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestCopyRuleBranchReports(t *testing.T) {
	for _, sample := range []struct {
		tail string
		want int
	}{
		{"if (stop) { break } else { return result }", 0},
		{"if (stop) break; else continue;", 1},
		{"consume(row);", 1},
	} {
		scan := newCopyRuleScan(t, sample.tail)
		if got := scan(); got != sample.want {
			t.Errorf("%s: got %d reports, want %d", sample.tail, got, sample.want)
		}
	}
}

func TestCopyTerminalBranch(t *testing.T) {
	for _, sample := range []struct {
		source string
		exits  bool
	}{
		{"for (const row of rows) { result = [...result, row]; if (stop) return result; else break }", true},
		{"while (more) { if (include) { result = result.concat(row) } if (stop) break; else throw error }", true},
		{"outer: while (more) { result = result.concat(row); if (stop) { break outer } else throw error }", true},
		{"while (more) { if (include) { result = result.concat(row) } if (stop) break; else continue }", false},
		{"while (more) { result = result.concat(row); if (stop) return result; else continue }", false},
		{"while (more) { result = result.concat(row); if (stop) return result; else process(row) }", false},
		{"while (more) { result = result.concat(row); if (stop) break; }", false},
		{"rows.forEach(row => { result = result.concat(row); if (stop) return; else return result })", false},
		{"while (more) { try { if (include) { result = result.concat(row); if (stop) return; else throw error } } catch { continue } }", false},
		{"let out = []; for (const batch of batches) for (const x of batch) { out = [...out, x]; if (stop) return out; else break }", false},
		{"for (const batch of batches) for (const x of batch) { out = [...out, x]; if (stop) return out; else { return [] } }", true},
		{"for (const batch of batches) try { for (const x of batch) { out = [...out, x]; if (stop) return out; else return [] } } finally { continue }", false},
		{"batches.forEach(batch => { for (const x of batch) { out = [...out, x]; if (stop) return out; else break } })", false},
		{"batches.map(function(batch) { for (const x of batch) { out = [...out, x]; if (stop) return out; else return [] } })", false},
		{"const append = batch => { for (const x of batch) { out = [...out, x]; if (stop) return out; else return [] } }; batches.map(append)", false},
	} {
		file := parseCopySource(sample.source)
		var assignment *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsBinaryExpression(node) {
				assignment = node
				break
			}
		}
		if assignment == nil {
			t.Fatalf("missing assignment in %s", sample.source)
		}
		owner := tsx.FindAncestor(assignment, func(node *ast.Node) bool {
			return ast.IsIterationStatement(node, false) || ast.IsArrowFunction(node)
		})
		if owner == nil || exitsLoopImmediately(assignment, owner) != sample.exits {
			t.Errorf("%s: want exit %v", sample.source, sample.exits)
		}
	}
}
