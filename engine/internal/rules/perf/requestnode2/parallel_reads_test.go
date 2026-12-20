package requestnode2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestParallelReadPolicyIdentity(t *testing.T) {
	const first = `{"from":"@app/reads","exports":["one","two"]}`
	const second = `{"from":"@app/reads","exports":["three","two"]}`
	for _, policy := range []string{
		"[" + first + "," + second + "]",
		`{"$map":[["@app/reads",{"$map":[["one",{"$set":[` + first + `]}],["two",{"$set":[` + first + "," + second + `]}],["three",{"$set":[` + second + `]}]]}]]}`,
	} {
		groups := parallelReadsFromPolicy([]byte(policy))
		if groups == nil {
			t.Fatal("missing read groups")
		}
		exports, _ := groups.Get("@app/reads")
		one, _ := exports.Get("one")
		two, _ := exports.Get("two")
		three, _ := exports.Get("three")
		if two.Len() != 2 || !two.Has(one.Values()[0]) || !two.Has(three.Values()[0]) || three.Has(one.Values()[0]) {
			t.Errorf("pairwise contracts lost group identity for %s", policy)
		}
	}
}

func TestReadContext(t *testing.T) {
	for _, test := range []struct {
		source  string
		allowed bool
	}{
		{"async function read(id=3n) {}", true},
		{"async function* read(id) {}", false},
		{"async function read({id}) {}", false},
		{"const read = async (id = null) => {}", true},
		{"let read = async () => {}", false},
		{"class Queries { async read(id = fetchId()) {} }", false},
		{"class Queries { async read(id = '🌙') {} }", true},
	} {
		file := parseSequentialHttp(test.source)
		var block *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsBlock(node) {
				block = node
			}
		})
		if block == nil || readContext(block) != test.allowed {
			t.Errorf("unexpected read context for %s", test.source)
		}
	}
}
