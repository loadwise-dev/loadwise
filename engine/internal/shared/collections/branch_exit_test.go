package collections

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestBranchEndsLoop(t *testing.T) {
	for _, sample := range []struct {
		body string
		want bool
	}{
		{"if (stop) return; else break", true},
		{"if (stop) { break } else { break }", true},
		{"if (stop) { break } else { notify(); return }", false},
		{"if (true) return; else continue", false},
		{"if (stop) { throw error } else { return result }", true},
		{"if (stop) return", false},
		{"if (stop) return; else next()", false},
		{"if (stop) continue; else break", false},
		{"if (stop) { if (retry) continue; return } else break", false},
		{"if (stop) { () => { return } } else break", false},
		{"inner: { if (stop) break inner; else return }", false},
		{"switch (key) { default: if (stop) break; else return }", false},
		{"try { if (stop) throw error; else return } catch { continue }", false},
		{"try {} catch { if (stop) return; else break } finally { continue }", false},
		{"try {} catch { continue } finally { if (stop) return; else break }", true},
	} {
		file := parseSource("while (more) {" + sample.body + "}")
		loop := file.Statements.Nodes[0]
		var branch *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsIfStatement(node) {
				branch = node
				break
			}
		}
		if branch == nil || BranchEndsLoop(branch, loop) != sample.want {
			t.Errorf("%s: want exit %v", sample.body, sample.want)
		}
	}
}
