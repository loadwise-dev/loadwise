package coreresource

import (
	"maps"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestListenersOnTheSameStream(t *testing.T) {
	got := pipeReports(t, `
import { PassThrough } from "node:stream";
declare const stop: () => void;
declare function open(): any;
class Store {
  io = { readable: open(), writable: open() };
  spare = { readable: open(), writable: open() };
  own() { this.io.readable.on("error", stop); this.io["writable"].on("error", stop); this.io.readable.pipe(this.io.writable); }
  crossed() { this.spare.readable.on("error", stop); this.spare.writable.on("error", stop); this.io.readable.pipe(this.spare.writable); }
}
function scopes() {
  { const first = new PassThrough(), sink = new PassThrough(); first.on("error", stop); sink.on("error", stop); first.pipe(sink); }
  { const first = new PassThrough(), sink = new PassThrough(); sink.on("error", stop); first.pipe(sink.setMaxListeners(1)); }
}
function chained() { const last = new PassThrough(); new PassThrough().on("error", stop).pipe(last.on("error", stop)); }
function aliased() { const joined = new PassThrough().on("error", stop).pipe(new PassThrough()); joined.on("error", stop); }
function outer() {
  const near = new PassThrough(), far = new PassThrough();
  near.on("error", stop); far.on("error", stop);
  return () => { near.pipe(far); };
}
function late() { const near = new PassThrough(), end = new PassThrough(); setTimeout(() => { near.on("error", stop); end.on("error", stop); }); near.pipe(end); }
`)
	want := map[string]string{
		"this.io.readable.pipe(this.spare.writable)": "names",
		"first.pipe(sink.setMaxListeners(1))":        "plain",
		"near.pipe(end)":                             "plain",
	}
	if !maps.Equal(got, want) {
		t.Errorf("reports = %v, want %v", got, want)
	}
}

func TestPipesOfOneLongFunction(t *testing.T) {
	const pipes = 10_000
	project := testprogram.New(t, map[string]string{"server.ts": "declare const open: () => any, stop: () => void;\nfunction run() {\n" +
		strings.Repeat("{ const from = open(), into = open(); from.on('error', stop); from.pipe(into); }\n", pipes) + "}\n"})
	unheard := 0
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(project.File(t, "server.ts")) {
			if isMethodCall(node, pipeMethod) {
				unheard += len(unheardStreams(node, []*ast.Node{streamMethodReceiver(node), tsx.Arguments(node)[0]}, project.Checker))
			}
		}
	})
	if unheard != pipes {
		t.Errorf("%d streams without a listener, want %d", unheard, pipes)
	}
}

func TestMessageListenersOfOneLongFile(t *testing.T) {
	const listeners = 12_000
	project := testprogram.New(t, map[string]string{"server.ts": `import WebSocket from "ws"; const socket = new WebSocket("wss://feed.example.com");
` + strings.Repeat("socket.on('message', (raw) => { JSON.parse(String(raw)) });\n", listeners)})
	file := project.File(t, "server.ts")
	project.Engine.FS = &programFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	proven := 0
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "parse" &&
				socketParseCrash(node, context) != nil {
				proven++
			}
		}
	})
	if proven != listeners {
		t.Errorf("%d crashes proven, want %d", proven, listeners)
	}
}
