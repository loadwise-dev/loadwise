package coreboundary

import (
	"math"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestAliasMemberReadStopsAtCycles(t *testing.T) {
	project := testprogram.New(t, map[string]string{"aliases.ts": "var first = second; var second = first; first();"})
	call := project.File(t, "aliases.ts").Statements.Nodes[2].Expression()
	if aliasMemberRead(call.Expression(), project.Checker) != nil {
		t.Fatal("a cyclic alias has no original member read")
	}
}

func TestRequiredBindingAt(t *testing.T) {
	evidence := &requireBindingEvidence{
		binding:                   model.ModuleBinding{Module: "child_process", Exported: new("*")},
		topLevelInitializationEnd: new(10), firstWrite: new(20),
	}
	for _, test := range []struct {
		position *int
		visible  bool
	}{{nil, false}, {new(9), false}, {new(10), true}, {new(19), true}, {new(20), false}} {
		if (requiredBindingAt(evidence, test.position) != nil) != test.visible {
			t.Errorf("visibility at %v should be %t", test.position, test.visible)
		}
	}
	evidence.firstWrite = new(int(math.MinInt))
	if requiredBindingAt(evidence, new(12)) != nil {
		t.Error("a nested write invalidates every position")
	}
	evidence.firstWrite = nil
	if requiredBindingAt(evidence, nil) != &evidence.binding {
		t.Error("an unmodified binding should remain visible in a function")
	}
}

func childProcessSource(source string) *ast.Node {
	const file = "/child.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, source, core.ScriptKindTS).AsNode()
}

func TestChildListenerIteratorTiming(t *testing.T) {
	const filename = "child.ts"
	project := testprogram.New(t, map[string]string{filename: `
declare function createChild(): any;
declare const listen: () => void;
const direct = createChild();
[1].forEach(() => direct.on("error", listen));
const reverse = createChild();
[1].findLast(() => reverse.on("error", listen));
const indexed = createChild();
[1]["findLastIndex"](() => indexed.once("error", listen));
const reduced = createChild();
[1].reduceRight(() => reduced.on("error", listen), 0);
const single = createChild();
[1].reduceRight(() => single.on("error", listen));
const empty = createChild();
[].findLast(() => empty.on("error", listen));
const later = createChild();
Promise.resolve().then(() => later.on("error", listen));
const custom = createChild();
({ findLast(task: () => void) {} }).findLast(() => custom.on("error", listen));
const skipped = createChild();
[,].forEach(() => skipped.on("error", listen));
const holes = createChild();
[,].findLast(() => holes.on("error", listen));
const pair = createChild();
[1, 2].reduceRight(() => pair.on("error", listen));
const typed = createChild();
const listeners: number[] = [1];
listeners.findLast(() => typed.on("error", listen));
const copied = createChild();
[...listeners].forEach(() => copied.on("error", listen));
`})
	for _, statement := range project.File(t, filename).Statements.Nodes {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		declaration := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		if declaration.Initializer() == nil || !ast.IsCallExpression(declaration.Initializer()) {
			continue
		}
		name := declaration.Name().Text()
		want := name == "single" || name == "empty" || name == "later" || name == "custom" || name == "skipped"
		if got := declarationLacksErrorListener(declaration, project.Checker); got != want {
			t.Errorf("%s lacks listener = %v, want %v", name, got, want)
		}
	}
}

func TestChildProcessUse(t *testing.T) {
	for _, test := range []struct {
		source string
		want   processUse
	}{
		{"child.on('close', f).prependOnceListener('error', g)", listenerUse},
		{"child['once'](event, f)", listenerUse},
		{"child.on('Error', f)", plainUse},
		{"child.on()", plainUse},
		{"child[key]('close', f)", escapingUse},
		{"keep(child.on('exit', f))", escapingUse},
		{"child.unref()", plainUse},
	} {
		root := childProcessSource(test.source)
		var reference *ast.Node
		tsx.ForEachDescendant(root, func(node *ast.Node) {
			if ast.IsIdentifier(node) && node.Text() == "child" {
				reference = node
			}
		})
		if got := useOf(reference); got != test.want {
			t.Errorf("%s: got %s, want %s", test.source, got, test.want)
		}
	}
}

func TestChildProcessMemberWrites(t *testing.T) {
	const source = `cp.spawn('before')
cp.spawn = patched
cp.spawn('after')
cp.fork ||= other
cp.exec ??= other
if (false) { cp.spawn = ignored }
if (flag) cp.execFile = other
function nested() { cp.spawn('maybe') }`
	var writes []*int
	var calls []*ast.Node
	tsx.ForEachDescendant(childProcessSource(source), func(node *ast.Node) {
		if ast.IsPropertyAccessExpression(node) && ast.IsBinaryExpression(node.Parent) {
			writes = append(writes, memberWritePosition(node))
		}
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	if len(writes) != 5 || writes[0] == nil || writes[1] != nil || writes[2] != nil ||
		writes[3] != nil || writes[4] == nil || *writes[4] != math.MinInt {
		t.Fatalf("unexpected assignment positions: %v", writes)
	}
	if len(calls) != 3 || mayReadReplacement(calls[0], *writes[0]) ||
		!mayReadReplacement(calls[1], *writes[0]) || !mayReadReplacement(calls[2], *writes[0]) {
		t.Error("only the top-level call before the assignment is certain to use the built-in")
	}
	if replacementKey("child_process", "spawn") == replacementKey("cross-spawn", "spawn") {
		t.Error("a replacement should apply to just one module")
	}
}
