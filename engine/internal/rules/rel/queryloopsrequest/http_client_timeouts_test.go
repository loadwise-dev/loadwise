package queryloopsrequest

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseClientSource(source string) *ast.SourceFile {
	const name = "/client.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
}

func TestClientBindingSyntax(t *testing.T) {
	for _, test := range []struct {
		source, module, exported string
	}{
		{"const {request: send} = require('node:https'); send(url)", "https", "request"},
		{"const send = require('got'); send(url)", "got", "*"},
		{"import {fetch as send} from 'undici'; send(url)", "undici", "fetch"},
		{"import send from 'node-fetch'; send(url)", "node-fetch", "default"},
		{"import * as send from 'got'; send(url)", "got", "*"},
		{"const send = require('got', opts); send(url)", "", ""},
		{"const {'request': send} = require('undici'); send(url)", "", ""},
	} {
		identifier := parseClientSource(test.source).Statements.Nodes[1].Expression().Expression()
		binding := importedBindingInFile(identifier)
		if test.module == "" {
			if binding != nil {
				t.Errorf("unexpected binding for %s", test.source)
			}
			continue
		}
		if binding == nil || binding.Module != test.module || binding.Exported == nil || *binding.Exported != test.exported {
			t.Errorf("%s: got %+v", test.source, binding)
		}
	}
}

func TestClientDispatcherSyntax(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"// setGlobalDispatcher(agent)", false},
		{"log('setGlobalDispatcher(agent)')", false},
		{"undici.setGlobalDispatcher\u00a0(agent)", true},
		{"undici['setGlobalDispatcher'](agent)", false},
		{"setGlobalDispatcher(agent)", true},
	} {
		if got := callsGlobalDispatcher(parseClientSource(test.source)); got != test.want {
			t.Errorf("%s: got %v", test.source, got)
		}
	}
}

func TestClientTimeoutAborts(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"req.on('timeout', () => log('timeout'))", false},
		{"req.once('timeout', function () { req.abort() })", true},
		{"req.setTimeout(ms, () => req.destroy())", true},
		{"req.setTimeout(ms)", false},
		{"req.on('timeout', handler)", true},
		{"req.on('error', handler)", false},
	} {
		if got := isTimeoutCall(parseClientSource(test.source).Statements.Nodes[0].Expression()); got != test.want {
			t.Errorf("%s: got %v", test.source, got)
		}
	}
}

func TestClientChainOrder(t *testing.T) {
	file := parseClientSource("((agent.get(url)).set(k, v).timeout(ms)).then(done);")
	outer := file.Statements.Nodes[0].Expression()
	var root *ast.Node
	tsx.ForEachDescendant(outer, func(node *ast.Node) {
		if ast.IsCallExpression(node) && ChainedName(node) == "get" {
			root = node
		}
	})
	if root == nil {
		t.Fatal("missing get()")
	}
	chain := ChainedCalls(root)
	var names []string
	for _, member := range chain.Calls {
		names = append(names, ChainedName(member))
	}
	if chain.Outer != outer || !slices.Equal(names, []string{"set", "timeout", "then"}) {
		t.Fatalf("wrong chain order or outer node: %v", names)
	}
}

func TestClientSuperagentConsumption(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"agent.get(url).set(k, v)", false},
		{"await agent.get(url).set(k, v)", true},
		{"agent.get(url).end(done)", true},
		{"agent.get(url).then(done).timeout(ms)", false},
	} {
		file := parseClientSource("async function run() { " + test.source + " }")
		var request *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) && ChainedName(node) == "get" {
				request = node
			}
		})
		if request == nil || superagentLacksLimit(request) != test.want {
			t.Errorf("wrong consumption result for %s", test.source)
		}
	}
}

func TestDescribeClientCall(t *testing.T) {
	for _, test := range []struct {
		source, module, exported string
		library                  model.HttpLibrary
		index                    int
		keys                     []string
	}{
		{"got(({url}))", "got", "got", "got", 0, []string{"timeout", "signal"}},
		{"got.get({url})", "got", "default", "got", 1, []string{"timeout", "signal"}},
		{"client['request'](url)", "undici", "*", "undici", 1, []string{"signal", "dispatcher", "headersTimeout", "bodyTimeout"}},
		{"fetch(url)", "undici", "fetch", "undici", 1, []string{"signal", "dispatcher"}},
		{"fetch(url)", "node-fetch", "default", "node-fetch", 1, []string{"signal", "timeout"}},
		{"client.get(url)", "https", "*", "http", -1, []string{"timeout", "signal", "agent"}},
		{"agent.del(url)", "superagent", "default", "superagent", -1, []string{"timeout"}},
		{"agent.del(url)", "got", "got", "", 0, nil},
		{"client.fetch(url)", "undici", "request", "", 0, nil},
	} {
		call := parseClientSource(test.source).Statements.Nodes[0].Expression()
		description := DescribeTimeoutCall(call, func(identifier *ast.Node) *model.ModuleBinding {
			return &model.ModuleBinding{Module: test.module, Exported: &test.exported}
		})
		if test.library == "" {
			if description != nil {
				t.Errorf("%s should not match %s", test.source, test.module)
			}
			continue
		}
		if description == nil || description.Library != test.library || description.OptionsIndex != test.index || !slices.Equal(description.LimitKeys, test.keys) {
			t.Errorf("%s: got %+v", test.source, description)
		}
	}
}
