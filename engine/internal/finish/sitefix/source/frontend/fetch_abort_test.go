package frontend

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func frontendCallInput(t *testing.T, text, name string) sitefix.Input {
	t.Helper()
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/rows.ts", Path: "/rows.ts"}, text, core.ScriptKindTS)
	for _, node := range tsx.Preorder(source) {
		if ast.IsIdentifier(node) && node.Text() == name && fixkit.CalleeCall(node) != nil {
			return sitefix.Input{Node: node, File: &sitefix.File{Source: source, Text: text}}
		}
	}
	t.Fatalf("no %s in %s", name, text)
	return sitefix.Input{}
}

func TestAbortFixPreservesRequestOptions(t *testing.T) {
	for _, example := range []struct {
		args  string
		offer bool
	}{
		{`url`, true},
		{`new URL('/rows', origin)`, true},
		{`new Request('/rows')`, true},
		{`new Request('/rows', {method: 'HEAD'})`, true},
		{`new Request('/rows', {method: 'POST'})`, false},
		{`new Request('/rows', {signal})`, false},
		{`new Request('/rows', {method})`, false},
		{`new Request('/rows', {...init})`, false},
		{`new Request('/rows', {['method']: 'PATCH'})`, false},
		{`new Request('/rows', options)`, false},
		{`new Request(otherRequest)`, false},
		{`new window.Request('/rows', {method: 'DELETE'})`, false},
		{`'/rows', {method: 'POST'}`, false},
		{`'/rows', {signal: currentSignal}`, false},
		{`'/rows', {method: 'GET', headers}`, true},
	} {
		text := `useEffect(() => { fetch(` + example.args + `); }, [url]);`
		result := reactFetchAbortFix(frontendCallInput(t, text, "fetch"))
		if (result != nil) != example.offer {
			t.Errorf("fetch(%s): offered = %t, want %t", example.args, result != nil, example.offer)
		}
		if result != nil && !result.RequiresReview {
			t.Errorf("fetch(%s): missing rejection handler still requires review", example.args)
		}
	}
}

func TestAbortFixRequiresAHandledCancellation(t *testing.T) {
	for _, example := range []struct {
		handler string
		review  bool
	}{
		{`error => { /* AbortError */ return Promise.reject(error) }`, true},
		{`error => { report("AbortError"); return Promise.reject(error) }`, true},
		{`error => { if (other.name === "AbortError") return; throw error }`, true},
		{`error => { if (error.name === "AbortError") return Promise.reject(error) }`, true},
		{`error => { if (error.name !== "AbortError") report(error); return Promise.reject(error) }`, true},
		{`error => error.name === "AbortError" && Promise.reject(error)`, true},
		{`error => { if (error.name === "AbortError") return; throw error }`, false},
		{`error => { if ("AbortError" !== error?.name) report(error) }`, false},
		{`error => error.name !== "AbortError" && report(error)`, false},
		{`error => error["name"] === "AbortError" ? null : Promise.reject(error)`, false},
	} {
		text := `useEffect(() => { fetch(url).catch(` + example.handler + `); }, [url]);`
		result := reactFetchAbortFix(frontendCallInput(t, text, "fetch"))
		if result == nil || result.RequiresReview != example.review {
			t.Errorf("%s: got %#v, want review=%t", example.handler, result, example.review)
		}
	}
}
