package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestModernSyntaxAdapters(t *testing.T) {
	const bridge = "return new Promise((resolve, reject) => this.then(resolve, reject))"
	const wrapper = "redundant-promise-wrapper"
	const jquery = "import jq from 'jquery'; "
	const body = "return new Promise((ok, fail) => { send(opts).then(ok, fail) });"
	const dispatch = "const send = opts.custom || jq.ajax; "
	const argumentsObject = "arguments-object"
	for _, test := range []struct {
		rule, code string
		want       int
	}{
		{wrapper, jquery + "function request(opts) {" + dispatch + body + "}", 0},
		{wrapper, jquery + "function request(opts) { return new Promise((ok, fail) => jq.ajax(opts).then(ok, fail)) }", 0},
		{wrapper, jquery + "jq.ajax = fetch; function request(opts) {" + dispatch + body + "}", 1},
		{wrapper, jquery + "function request(opts) {" + dispatch + "return new Promise(function send(ok, fail) { send(opts).then(ok, fail) })}", 1},
		{wrapper, jquery + "function request(opts, jq) {" + dispatch + body + "}", 1},
		{wrapper, "import jq from 'http'; function request(opts) {" + dispatch + body + "}", 1},
		{wrapper, jquery + "function request(opts) {const send = fetch; " + body + "}", 1},
		{wrapper, jquery + "function request(opts) {" + dispatch + "return new Promise(ok => send(opts).then(ok))}", 1},
		{wrapper, jquery + "function request(opts) {" + dispatch + "return new Promise((send, fail) => send(opts).then(send, fail))}", 1},
		{wrapper, "class Task extends Promise { promise() { " + bridge + " } }", 0},
		{wrapper, "class Task extends Promise { promise() { return new Promise((ok, fail) => { this.then(ok, fail) }); } }", 0},
		{wrapper, "class Task { promise() { " + bridge + " } }", 1},
		{wrapper, "new Promise((ok, fail) => request().then(ok, err => fail(err.message)))", 0},
		{wrapper, "new Promise((ok, fail) => request().then(ok, log.error))", 0},
		{wrapper, "new Promise((ok, fail) => request().then(ok, fail))", 1},
		{wrapper, "class Task extends Other { promise() { " + bridge + " } }", 1},
		{wrapper, "class Task extends Promise { static promise() { " + bridge + " } }", 1},
		{wrapper, "class Task extends Promise { promise() { return new Promise((ok, fail) => load().then(ok, fail)) } }", 1},
		{wrapper, "class Task extends Promise { promise() { return new Promise(ok => this.then(ok)) } }", 1},
		{wrapper, "class Task extends Promise { promise() { return new Promise(function(ok, fail) {this.then(ok, fail)}) } }", 1},
		{wrapper, "class Task extends Promise { promise() { return new Promise((ok, fail) => this.inner.then(ok, fail)) } }", 1},
		{wrapper, "class Task extends Promise { promise() { return new Promise((ok, fail) => this.then(ok)) } }", 1},
		{argumentsObject, "function queue() { window.dataLayer?.push(arguments as unknown as Entry) }", 0},
		{argumentsObject, "function queue() { window.dataLayer.push((arguments as IArguments)) }", 0},
		{argumentsObject, "function queue() { window.dataLayer.push(arguments[0] as Entry) }", 1},
		{argumentsObject, "function queue() { window.dataLayer.push(arguments as Entry, 2) }", 1},
		{argumentsObject, "function queue() { consume(arguments as unknown as Entry) }", 1},
		{argumentsObject, "function queue() { window.dataLayer.push([...arguments] as Entry) }", 1},
		{argumentsObject, "function queue() { window.dataLayer.push(arguments as Entry); consume(arguments[0]) }", 1},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/app.ts", Path: tspath.Path("/p/app.ts")}, test.code, core.ScriptKindTS)
		got := 0
		for _, finding := range checkModernSyntax(source, "app.ts", nil) {
			if finding.RuleID() == test.rule {
				got++
			}
		}
		if got != test.want {
			t.Errorf("%s: got %d %s findings, want %d", test.code, got, test.rule, test.want)
		}
	}
}
