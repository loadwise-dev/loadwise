package coreuncaught

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func uncaughtSource(text string) *ast.SourceFile {
	const name = "/src/server.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, text, core.ScriptKindTS)
}

func TestShutdownNameWords(t *testing.T) {
	for _, test := range []struct {
		name string
		want []string
	}{
		{"gracefulShutdown", []string{"graceful", "shutdown", "gracefulshutdown"}},
		{"HTTPServerShutDown", []string{"http", "server", "shut", "down", "httpserver", "servershut", "shutdown"}},
		{"#SHUT_$DOWN", []string{"", "shut", "down", "shut", "shutdown"}},
		{"exit2Now", []string{"exit2", "now", "exit2now"}},
		{"RÉSUMÉ$STOP", []string{"résumé", "stop", "résuméstop"}},
	} {
		if got := nameWords(test.name); !slices.Equal(got, test.want) {
			t.Errorf("nameWords(%q) = %q, want %q", test.name, got, test.want)
		}
	}
}

func TestUncaughtCallbackArguments(t *testing.T) {
	for _, test := range []struct {
		call string
		want []string
	}{
		{"promise.then(ok, fail, extra)", []string{"ok", "fail"}},
		{"events.on(event, handler, other)", []string{"handler"}},
		{"events.once()", nil},
		{"setTimeout(handler, delay, extra)", []string{"handler"}},
	} {
		call := uncaughtSource(test.call).Statements.Nodes[0].Expression()
		var got []string
		for _, argument := range callbackArguments(call, calleeName(call)) {
			got = append(got, argument.Text())
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s callbacks = %q, want %q", test.call, got, test.want)
		}
	}
}

func TestUncaughtSignedNumbers(t *testing.T) {
	for _, test := range []struct {
		value                      string
		signed, nonNullish, truthy bool
	}{
		{"-1", true, true, true}, {"+0", true, true, false}, {"-0n", true, true, false},
		{"-2n", true, true, true}, {"+2n", false, false, false}, {"-(-1)", false, false, false},
		{"null", false, false, false}, {"''", false, true, false}, {"false", false, true, false},
	} {
		value := uncaughtSource(test.value).Statements.Nodes[0].Expression()
		if isSignedNumberLiteral(value) != test.signed || isNonNullishLiteral(value) != test.nonNullish || isTruthyLiteral(value, nil) != test.truthy {
			t.Errorf("unexpected literal classification for %s", test.value)
		}
	}
}

func TestUncaughtEscapingThrows(t *testing.T) {
	for _, test := range []struct {
		source string
		ends   bool
	}{
		{"function handler() { throw 1 }", true},
		{"async function handler() { throw 1 }", false},
		{"function handler() { function inner() { throw 1 } }", false},
		{"function handler() { try { throw 1 } catch {} }", false},
		{"function handler() { try { throw 1 } catch { throw 2 } }", true},
		{"function handler() { try { throw 1 } finally { if (-1) return } }", false},
		{"function handler() { try { throw 1 } finally { if (0) return } }", true},
	} {
		source := uncaughtSource(test.source)
		got, known := endsOrRethrows(source.Statements.Nodes[0], &rule.Context{File: source})
		if !known || got != test.ends {
			t.Errorf("%s returned (%v, %v), want (%v, true)", test.source, got, known, test.ends)
		}
	}
}
