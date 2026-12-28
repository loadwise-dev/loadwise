package astkit

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestArgumentsPreserveParserNodes(t *testing.T) {
	var factory ast.NodeFactory
	plain := factory.NewIdentifier("value")
	written := factory.NewAsExpression(plain, factory.NewIdentifier("Result"))
	arguments := make([]*ast.Node, 2, 3)
	arguments[0], arguments[1] = plain, written
	call := factory.NewCallExpression(factory.NewIdentifier("read"), nil, nil, factory.NewNodeList(arguments), 0)
	if got := Arguments(call); !slices.Equal(got, arguments) {
		t.Fatal("ordinary arguments changed")
	} else if &got[0] != &arguments[0] || cap(got) != len(got) {
		t.Fatal("ordinary calls should reuse the parser slice without exposing spare capacity")
	}
	annotation := factory.NewIdentifier("Result")
	annotation.Flags |= ast.NodeFlagsReparsed
	cast := factory.NewAsExpression(plain, annotation)
	call.ArgumentList().Nodes = []*ast.Node{written, cast, cast}
	if got := Arguments(call); !slices.Equal(got, []*ast.Node{written, plain, plain}) {
		t.Fatal("JSDoc casts were not unwrapped")
	}
	if call.ArgumentList().Nodes[1] != cast {
		t.Fatal("unwrapping modified the parser's argument list")
	}
}

func BenchmarkPlainArguments(b *testing.B) {
	var factory ast.NodeFactory
	arguments := factory.NewNodeList([]*ast.Node{factory.NewIdentifier("left"), factory.NewIdentifier("right")})
	call := factory.NewCallExpression(factory.NewIdentifier("read"), nil, nil, arguments, 0)
	for b.Loop() {
		Arguments(call)
	}
}
