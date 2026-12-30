package queryloopsrequest

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func timeoutSource(text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/src/http.ts", Path: "/src/http.ts"}, text, core.ScriptKindTS)
}

func TestDescribeCallOptions(t *testing.T) {
	for _, test := range []struct {
		source string
		index  int
	}{
		{"axios()", 1}, {"axios(config)", 0}, {"axios({url}, other)", 0},
		{"axios(flag ? 'a' : 'b')", 1}, {"axios(flag ? 'a' : config)", 0},
		{"axios(url + path)", 1}, {"axios(`/${path}`)", 1}, {"axios(url, opts)", 1},
		{"axios.request(opts)", 0}, {"axios['options'](url)", 1}, {"axios?.post(url, data)", 2},
		{"axios.put(url)", 2}, {"axios.patch(url)", 2}, {"axios.head(url)", 1}, {"axios.delete(url)", 1},
		{"axios.get(url)", 1}, {"axios.constructor(url)", -1}, {"axios[method](url)", -1}, {"other.get(url)", -1},
	} {
		call := timeoutSource(test.source).Statements.Nodes[0].Expression()
		target := DescribeCall(call, nil, nil)
		if test.index < 0 {
			if target != nil {
				t.Errorf("%s: unexpected target %+v", test.source, target)
			}
			continue
		}
		if target == nil || target.Library != "axios" || target.Receiver.Text() != "axios" || target.OptionsIndex != test.index ||
			!slices.Equal(target.LimitKeys, []string{"timeout", "signal"}) || target.LimitProperty != "timeout" {
			t.Errorf("%s: got %+v, want axios with options at %d", test.source, target, test.index)
		}
	}
	call := timeoutSource("fetch(url)").Statements.Nodes[0].Expression()
	target := DescribeCall(call, func(*ast.Node) bool { return true }, nil)
	if target == nil || target.Library != "fetch" || target.OptionsIndex != 1 || target.LimitProperty != "signal" || !slices.Equal(target.LimitKeys, []string{"signal"}) {
		t.Errorf("fetch takes precedence: %+v", target)
	}
}

func TestTimeoutRegistration(t *testing.T) {
	if err := rule.Verify(); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rule.PortedUnits()["R-rel-query-loops-request"], "http-call-without-timeout") {
		t.Fatal("missing HTTP timeout entry")
	}
}

func TestTimeoutURLShapes(t *testing.T) {
	for _, test := range []struct {
		source             string
		relative, loopback bool
	}{
		{"fetch('/orders')", true, false},
		{"fetch('//host')", false, false},
		{"fetch(`/orders/${id}`)", true, false},
		{"fetch(flag ? '/a' : '/b')", true, false},
		{"fetch(flag ? '/a' : '//b')", false, false},
		{"fetch('HTTP://LOCALHOST:123/')", false, true},
		{"fetch('http://localhost.example')", false, false},
		{"fetch(`https://[::1]/${id}`)", false, true},
		{"fetch('http://127.0.0.1')", false, true},
		{"fetch('http://127.0.0.11')", false, false},
	} {
		call := timeoutSource(test.source).Statements.Nodes[0].Expression()
		if isRootRelativeUrl(tsx.Arguments(call)[0], nil, make(map[*ast.Node]bool)) != test.relative || loopbackUrl.Test(firstUrlText(call)) != test.loopback {
			t.Errorf("wrong URL classification for %s", test.source)
		}
	}
}

func TestTimeoutRaceSiblings(t *testing.T) {
	for _, test := range []struct {
		source string
		raced  bool
	}{
		{"Promise.race([(fetch(url)).then(done).catch(fail), setTimeout(stop)])", true},
		{"Promise.race([fetch(url), AbortSignal.timeout(10)])", true},
		{"Promise.all([fetch(url), setTimeout(stop)])", false},
		{"Promise.race([fetch(setTimeout(stop)), other])", false},
		{"Promise.race([fetch(url), resetTimeout(stop)])", false},
		{"Promise.race([fetch(url), setTimeout (stop)])", false},
	} {
		var fetch *ast.Node
		for _, node := range tsx.Preorder(timeoutSource(test.source)) {
			if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "fetch" {
				fetch = node
				break
			}
		}
		if fetch == nil || isRacedAgainstTimer(fetch, nil) != test.raced {
			t.Errorf("wrong timer evidence for %s", test.source)
		}
	}
}

func TestTimeoutClientImports(t *testing.T) {
	for _, test := range []struct {
		source string
		client bool
	}{
		{"import 'client-only'", true},
		{"import { useState as state } from 'react'", true},
		{"import { state as useState } from 'react'", false},
		{"import type { useMemo } from 'react'", false},
		{"import { type useEffect, other } from 'react'", false},
		{"import * as React from 'react'", false},
		{"import { useMutation as mutate } from '@tanstack/react-query'", true},
		{"import { useMutation } from 'react-query'", true},
		{"import { QueryClient, type useMutation } from '@tanstack/react-query'", false},
		{"import { QueryClient as useMutation } from '@tanstack/react-query'", false},
		{"import { useMutation } from './server'", false},
	} {
		if importsClientModule(timeoutSource(test.source)) != test.client {
			t.Errorf("wrong client import classification for %s", test.source)
		}
	}
}
