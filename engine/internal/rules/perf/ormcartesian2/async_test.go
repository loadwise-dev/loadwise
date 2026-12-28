package ormcartesian2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseAwaitSource(source string) *ast.SourceFile {
	const filename = "/await.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, source, core.ScriptKindTS)
}

func TestGuardAfterAwait(t *testing.T) {
	for _, test := range []struct {
		body string
		want bool
	}{
		{"const { nested: [item,, {value}] } = await read(); if (!ok) return;", true},
		{"const { nested: [item,, {value}] } = await read(); if (!ok) return value;", false},
		{"const [item] = (await read()) as Result; if (!item) throw err;", false},
		{"value = await read(); if (ok) { log(); throw err; }", true},
		{"value = await read(); if (ok) return value;", false},
		{"await read(); if (isCancelled()) return;", false},
		{"await read(); if (isCanceled()) return;", false},
		{"await read(); if (ref.current) return;", false},
		{"await read(); if (isMountedNow()) return;", true},
		{"await read(); if (ok) return await other();", false},
		{"await read(); if (ok) return; else work();", false},
		{"await read(); work(); if (ok) return;", false},
		{"const a = await read(), b = 1; if (!ok) return;", false},
	} {
		file := parseAwaitSource("async function example() { " + test.body + " }")
		var first *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsAwaitExpression(node) {
				first = node
				break
			}
		}
		if got := guardAfterAwait(first) != nil; got != test.want {
			t.Errorf("guardAfterAwait(%q) = %v, want %v", test.body, got, test.want)
		}
	}
}

func TestHasNoMethodOption(t *testing.T) {
	for source, want := range map[string]bool{
		"({headers, signal})": true, "({method: 'GET'})": false, "({method})": false, "({['method']: 'POST'})": false,
		"({[key]: true})": false, "({...options})": false, "options": false, "({Method: 1})": true,
	} {
		if got := hasNoMethodOption(parseAwaitSource(source).Statements.Nodes[0].Expression()); got != want {
			t.Errorf("hasNoMethodOption(%q) = %v, want %v", source, got, want)
		}
	}
}

func TestLiteralAwaitOrderAndExclusions(t *testing.T) {
	for _, test := range []struct {
		body                             string
		anchor                           string
		shared, twin, combinator, writes bool
	}{
		{"[await read(), await pending, await (other())]", "other", false, false, false, false},
		{"({ z: await read(), a: await other(), x: count++ })", "other", false, false, false, true},
		{"db.$transaction(async tx => [await tx.items.find(), await get(tx)])", "get", true, false, false, false},
		{"ok ? [await read(), await other()] : await Promise.all([other(),read()])", "other", false, true, false, false},
		{"Promise.allSettled([await read(), await other()])", "other", false, false, true, false},
	} {
		file := parseAwaitSource("async function example() { return " + test.body + "; }")
		var literal *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				if found, ok := literalAwaiting(node); ok {
					literal = found.literal
					break
				}
			}
		}
		if literal == nil {
			t.Fatalf("literal not found for %s", test.body)
		}
		awaits := directAwaits(literal)
		names := awaitedCallNames([]*ast.Node{reportAnchor(awaits)})
		if names[0] == nil || *names[0] != test.anchor || sharesTransactionClient(literal, awaits) != test.shared ||
			isSerialTwinOfCombinator(literal, awaits) != test.twin || isCombinatorArgument(literal) != test.combinator ||
			writesSomething(literal) != test.writes {
			t.Errorf("wrong anchor or exclusions for %s", test.body)
		}
	}
}

func TestInProcessWork(t *testing.T) {
	file := parseAwaitSource("import * as cert from '@peculiar/asn1-schema'; import { f as g } from 'pkijs'; async function run(){ return [await cert.run(), await g(), await crypto.subtle.digest(), await subtle.generateKey(), await fetch()]; }")
	for _, node := range tsx.Preorder(file) {
		if ast.IsArrayLiteralExpression(node) {
			if got := countWithIO(directAwaits(node), file); got != 2 {
				t.Fatalf("IO waits = %d, want 2", got)
			}
			return
		}
	}
	t.Fatal("missing array")
}
