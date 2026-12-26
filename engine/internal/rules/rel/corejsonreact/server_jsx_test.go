package corejsonreact

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestEmptyListPlaceholder(t *testing.T) {
	const source = `export function List(rows: any) {
		return rows.map(row => {
			if (!row) return <></>;
			if (row.edit) return <><input /></>;
			return <Row key={row.id} />;
		});
	}`
	context := reactTestContext(t, "/demo.tsx", source)
	var messages []string
	for _, finding := range checkReactBugs(context, "demo.tsx", "") {
		if finding.RuleID() == "react-list-missing-key" && finding.String("contextualReason") == "" {
			messages = append(messages, finding.String("message"))
		}
	}
	if len(messages) != 2 || !strings.Contains(messages[0], "null") || !strings.Contains(messages[1], "Fragment key") {
		t.Errorf("expected skip guidance only for empty fragment, got %v", messages)
	}
}

func TestReactEmailListContext(t *testing.T) {
	const imports = `import { Link as Action } from '@react-email/components';`
	const template = `export const Notice = (rows: any) => <ul>{rows.map(row =>
		<li><b>{row.title}</b><Action href={row.url}>Read</Action></li>)}</ul>;`
	const preview = `Notice.PreviewProps = { rows: [] };`
	const email = imports + template + preview
	for _, sample := range []struct {
		source     string
		contextual bool
	}{
		{email, true},
		{imports + template, false},
		{imports + template + "Other.PreviewProps = {};", false},
		{"'use client';" + email, false},
		{strings.Replace(email, "@react-email/components", "ui", 1), false},
		{strings.Replace(email, "import {", "import type {", 1), false},
		{strings.Replace(email, "rows: any", "rows: any, Action: any", 1), false},
		{strings.Replace(email, "<li>", "<li onClick={open}>", 1), false},
		{strings.Replace(email, "<li>", "<li contentEditable>", 1), false},
		{strings.Replace(email, "<li>", "<li><span {...props} />", 1), false},
		{strings.Replace(email, "<li>", "<li><input />", 1), false},
		{strings.Replace(email, "<li>", "<li><Widget />", 1), false},
	} {
		if flags := listKeyContextFlags(t, sample.source, ""); len(flags) != 1 || flags[0] != sample.contextual {
			t.Errorf("for %s got contextual flags %v, want [%v]", sample.source, flags, sample.contextual)
		}
	}
}

func TestClassicStringJSXFactory(t *testing.T) {
	const factory = "export function emit(tag: string, props: object, ...children: string[]): string { return tag + children.join('') }"
	const imported = "import { emit as serialize } from './render';"
	const list = "export const List = (items: any) => items.map(item => <item>{item.name}</item>);"
	for _, example := range []struct {
		source, implementation string
		wantFinding            bool
	}{
		{imported + list, factory, false},
		{imported + list, "export function emit(tag: string): object { return {tag} }", true},
		{imported + list, "", true},
		{"import type { emit as serialize } from './render';" + list, factory, true},
		{"import React from 'react';" + imported + list, factory, true},
		{"/** @jsx React.createElement */\n" + imported + list, factory, true},
		{"/** @jsxRuntime automatic */\n" + imported + list, factory, true},
		{imported + "export function render(serialize: any, items: any) { return items.map(item => <Row />) }", factory, true},
		{"import { Component } from 'inferno';" + list, "", true},
	} {
		const filename = "/document.tsx"
		context := reactProjectContext(t, filename, map[string]string{filename: example.source, "/render.ts": example.implementation})
		context.Program.Options.Jsx = core.JsxEmitReact
		context.Program.Options.JsxFactory = "serialize"
		found := false
		for _, finding := range checkReactBugs(context, "document.tsx", "") {
			if finding.RuleID() == "react-list-missing-key" {
				found = true
			}
		}
		if found != example.wantFinding {
			t.Errorf("for %q and renderer %q got finding=%t", example.source, example.implementation, found)
		}
	}
}

func TestSnabbdomListFactory(t *testing.T) {
	const imported = "import { jsx } from './view';"
	const list = "export const List = (items: any) => items.map(item => <li>{item.name}</li>);"
	const factory = "import { jsx as render } from 'snabbdom';"
	const wrapper = "export function jsx(tag: string, props: any, ...children: any[]) { return render(tag, props, ...children) }"
	const adapter = factory + wrapper
	const jsxTypes = "export namespace jsx { export namespace JSX { export type Element = object; export type IntrinsicElements = Record<string, object> } }"
	for _, sample := range []struct {
		name, source, implementation string
		wantFinding                  bool
	}{
		{"barrel", imported + list, adapter, false},
		{"merged JSX types", imported + list, adapter + jsxTypes, false},
		{"runtime namespace", imported + list, adapter + "export namespace jsx { export const enabled = true }", true},
		{"React with JSX types", imported + list, "import { jsx as render } from 'react/jsx-runtime';" + wrapper + jsxTypes, true},
		{"React renderer", imported + list, "import { jsx as render } from 'react/jsx-runtime';" + wrapper, true},
		{"unresolved", imported + list, "", true},
		{"mixed file", "import React from 'react';" + imported + list, adapter, true},
		{"type import", imported + list, "import type { jsx as render } from 'snabbdom';" + wrapper, true},
		{"different function", imported + list, "import { h as render } from 'snabbdom';" + wrapper, true},
		{"automatic", "/** @jsxRuntime automatic */\n" + imported + list, adapter, true},
		{"shadowed factory", imported + "export function List(items: any, jsx: any) { return items.map(item => <li/>) }", adapter, true},
		{"mixed renderer", imported + list, factory + "export function jsx(tag: string) { if (tag) return render(tag); return null }", true},
	} {
		context := reactProjectContext(t, "/list.tsx", map[string]string{
			"/list.tsx":        sample.source,
			"/view/index.ts":   "export * from './adapter';",
			"/view/adapter.ts": sample.implementation,
		})
		context.Program.Options.Jsx = core.JsxEmitReact
		context.Program.Options.JsxFactory = "jsx"
		found := false
		for _, finding := range checkReactBugs(context, "list.tsx", "") {
			if finding.RuleID() == "react-list-missing-key" {
				found = true
			}
		}
		if found != sample.wantFinding {
			t.Errorf("%s: finding=%v, want %v", sample.name, found, sample.wantFinding)
		}
	}
}

func TestServerJSXListKeys(t *testing.T) {
	const items = "export function List(items: any) { return items.map(item => <li>{item.name}</li>) }"
	const renderer = "import {renderToString} from 'hono/jsx/dom/server';"
	const wrapper = "export { jsx, jsxs, Fragment } from 'hono/jsx/jsx-runtime';"
	const local = "/** @jsxImportSource ./renderer */\n"
	const component = local + "import type { FC } from 'hono/jsx';"
	const factory = "import { jsx as html } from 'hono/jsx/jsx-runtime';"
	const browser = "export {jsx, jsxs, Fragment} from './browser';"
	for _, example := range []struct {
		project, prefix, runtime string
		wantFinding              bool
	}{
		{"@kitajs/html", "", "", false},
		{"react", "/** @jsxImportSource @kitajs/html */", "", false},
		{"@kitajs/html", "/** @jsxImportSource react */", "", true},
		{"@kitajs/html", "import React from 'react';", "", true},
		{"@kitajs/html-tools", "", "", true},
		{"react", "import { html } from '@kitajs/html';", "", true},
		{"react", "const note = '@jsxImportSource @kitajs/html';", "", true},
		{"hono/jsx", "", "", false},
		{"hono/jsx/dom", renderer, "", true},
		{"hono/jsx", "'use client';", "", true},
		{"hono/jsx", "/** @jsxRuntime classic */", "", true},
		{"hono/jsx", "import { render } from 'hono/jsx/dom';", "", true},
		{"react", renderer, "", true},
		{"", local + renderer, wrapper, false},
		{"", component, factory + "export const jsx = (tag, props, key) => { if (props) props.children = normalize(props.children); return html(tag, props, key); }; export { jsx as jsxs };", false},
		{"", component, "export {jsx as html} from 'hono/jsx/jsx-runtime';" + browser, true},
		{"", component, factory + browser, true},
		{"", component, factory + "export const jsx = (html) => html();", true},
		{"", component, factory + "export const jsx = (x) => x ? html(x) : client(x);", true},
		{"", component, "export {jsx} from 'hono/jsx/jsx-runtime'; export {jsxs} from './browser';", true},
		{"", component, "export {jsx} from 'hono/jsx/jsx-runtime'; import {jsx} from './browser'; export {jsx as jsxs};", true},
		{"", local + renderer, "import { jsx as html } from 'hono/jsx/jsx-runtime'; export const jsx = (...args: any[]) => html(...args);", false},
		{"", local + "import type { FC } from 'hono/jsx';", wrapper, false},
		{"", local + renderer, "export * from 'react/jsx-runtime';", true},
		{"", local + renderer, "export type { JSX } from 'hono/jsx/jsx-runtime';", true},
		{"", local + renderer, "import { type jsx } from 'hono/jsx/jsx-runtime';", true},
		{"", local + renderer, wrapper + "import React from 'react';", true},
		{"", local + renderer, "", true},
		{"", local + renderer + "import { h } from 'preact';", wrapper, true},
	} {
		const filename = "/list.tsx"
		context := reactProjectContext(t, filename, map[string]string{
			filename:                   example.prefix + "\n" + items,
			"/renderer/jsx-runtime.ts": example.runtime,
			"/renderer/browser.ts":     "export { jsx, jsxs, Fragment } from 'react/jsx-runtime';",
		})
		found := false
		for _, finding := range checkReactBugs(context, "list.tsx", example.project) {
			if finding.RuleID() == "react-list-missing-key" {
				found = true
			}
		}
		if found != example.wantFinding {
			t.Errorf("project %q with %q and runtime %q: found=%t", example.project, example.prefix, example.runtime, found)
		}
	}
}

func TestWrappedHonoRuntimeInBrowserFiles(t *testing.T) {
	const list = "/** @jsxImportSource ./renderer */\nexport function List(items: any) { return items.map(item => <li>{item.name}</li>) }"
	for _, sample := range []struct {
		source     string
		contextual bool
	}{
		{list, true},
		{list + "\nimport { cache } from './cache';", true},
		{"'use client';\n" + list, false},
		{list + "\nimport React from 'react';", false},
		{list + "\nimport { createRoot } from 'react-dom/client';", false},
		{list + "\nimport { render } from 'hono/jsx/dom';", false},
		{list + "\nimport { createRoot } from 'hono/jsx/dom/client';", false},
	} {
		const filename = "/list.tsx"
		context := reactProjectContext(t, filename, map[string]string{
			filename:                   sample.source,
			"/renderer/jsx-runtime.ts": "export { jsx, jsxs, Fragment } from 'hono/jsx/jsx-runtime';",
		})
		var flags []bool
		for _, finding := range checkReactBugs(context, "list.tsx", "./renderer") {
			if finding.RuleID() == "react-list-missing-key" {
				flags = append(flags, finding.String("contextualReason") != "")
			}
		}
		if len(flags) != 1 || flags[0] != sample.contextual {
			t.Errorf("for %q got contextual flags %v, want [%v]", sample.source, flags, sample.contextual)
		}
	}
}
