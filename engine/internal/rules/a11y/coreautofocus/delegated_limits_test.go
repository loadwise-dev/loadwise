package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// handlerPage is a list whose click handler has the given body.
func handlerPage(body string) string {
	return `function List({ rows, wide, html }) {
  const onListClick = (event) => {
    ` + body + `
  };
  return <div onClick={onListClick}><Body html={html} /></div>
}`
}

func TestHandlerThatMayActOnMoreThanAControl(t *testing.T) {
	for _, body := range []string{
		// The name holds a control only in one of two cases.
		`let hit = event.target; if (wide) hit = event.target.closest('a[href]'); if (hit) open(hit.href);`,
		`let hit = event.target; wide && (hit = event.target.closest('a[href]')); if (hit) open(hit.href);`,
		`let hit = event.target; if (wide) { hit = event.target.closest('a[href]') } else { track(hit) } if (hit) open(hit.href);`,
		`let hit = rows[0]; while (wide.next()) { hit = event.target.closest('a[href]') } if (hit) open(hit.href);`,
		// These comparisons also hold when no link was clicked.
		`const link = event.target.closest('a[href]'); if (link?.href !== null) open(link?.href);`,
		`const link = event.target.closest('a[href]'); if (link !== undefined) open(link?.href);`,
		`const link = event.target.closest('a[href]'); if (link !== false) open(link?.href);`,
		`const link = event.target.closest('a[href]'); if (link?.href === null) return; open(link?.href);`,
		`const address = event.target.closest('a[href]')?.href; if (address === null) return; open(address);`,
		// A navigation or a request is an action.
		`const link = event.target.closest('a[href]'); if (link) { follow(link.href); return } router.replace('/list');`,
		`const link = event.target.closest('a[href]'); if (link) { follow(link.href); return } location.replace('/list');`,
		`const link = event.target.closest('a[href]'); if (link) { follow(link.href); return } api.get('/list');`,
	} {
		assertClickContext(t, jsxPage(handlerPage(body)), false)
	}
	for _, body := range []string{
		`let link = null; if (wide) link = event.target.closest('a[href]'); if (link) open(link.href);`,
		`const link = event.target.closest('a[href]'); if (link === null) return; open(link.href);`,
		`const link = event.target.closest('a[href]'); if (link !== null) open(link.href);`,
		`const link = event.target.closest('a[href]'); if (link == null) return; open(link.href);`,
		`const address = event.target.closest('a[href]')?.href; if (address === undefined) return; open(address);`,
		`const link = event.target.closest('a[href]'); if (!link) return; open(link.href.replace('/a', '/b'));`,
	} {
		assertClickContext(t, jsxPage(handlerPage(body)), true)
	}
}

func TestSelectorOfAMarkedButtonIsReadWhole(t *testing.T) {
	const source = `function Bar({ rows }) {
  const onBarClick = (event) => {
    const hit = event.target.closest('.save');
    if (hit) run(hit.id);
  };
  return <div onClick={onBarClick}><Line /></div>
}
function Line() {
  return <p id="line"><button type="button" className="save">Save</button></p>
}`
	variants(t, source, map[string]string{
		"'.save'":                           "'p:has(.save)'",
		".save')":                           ".save, :is(p, .save)')",
		"  const onBarClick = (event) => {": "  const mark = (line) => { line.classList.add('save') }\n  const onBarClick = (event) => {",
	}, jsxPage)
	variants(t, `<template><div @click="onBarClick" v-html="html" /></template>
<script setup>
const html = '<button data-save-row="1">Save</button>'
function onBarClick(event) {
  const hit = event.target.closest('[data-save-row]')
  if (hit) run(hit.dataset.saveRow)
}
function mark(line) {
  line.title = 'x'
}
</script>`, map[string]string{"line.title = 'x'": "line.dataset.saveRow = '1'"}, vuePage)
}

// assertImportedContext checks a component whose parts are other files of the project.
func assertImportedContext(t *testing.T, source string, files map[string]string, contextual bool) {
	t.Helper()
	files["/app/bar.tsx"] = source
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/bar.tsx", Path: "/app/bar.tsx"}, source, core.ScriptKindTSX)
	document := a11ycore.JSXDocument(file, "/app/bar.tsx")
	for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
		if finding.RuleID() != "a11y-clickable-non-interactive" {
			continue
		}
		if _, found := finding.Get("contextualReason"); found != contextual {
			t.Errorf("contextual=%v, want %v in %v", found, contextual, files)
		}
		return
	}
	t.Errorf("missing clickable finding for %s", source)
}

func TestMarkIsLookedUpInEveryFileThatMayWriteIt(t *testing.T) {
	const source = `import { Row } from './row'
export function Bar({ rows }) {
  const onBarClick = (event) => {
    const hit = event.target.closest('[data-pick]');
    if (hit) run(hit.dataset.pick);
  };
  return <div onClick={onBarClick}><All /><Row rows={rows} /></div>
}
function All() { return <button data-pick="all">All</button> }`
	const buttonRow = `export function Row() { return <button data-pick="1">x</button> }`
	const plainRow = `export function Row() { return <li data-pick="1">x</li> }`
	assertImportedContext(t, source, map[string]string{"/app/row.tsx": buttonRow}, true)
	assertImportedContext(t, source, map[string]string{"/app/row.tsx": plainRow}, false)
	// The file behind an alias is not found, so what it writes is not known.
	assertImportedContext(t, strings.Replace(source, "'./row'", "'@/row'", 1), map[string]string{"/app/row.tsx": buttonRow}, false)
}

func TestMarkBesideAnIconBehindAnAlias(t *testing.T) {
	const source = `import { %s } from '@/parts'
export function Note() {
  const onNoteClick = (event) => {
    const hit = event.target.closest('[data-jump]');
    if (hit) run(hit.dataset.jump);
  };
  return <div onClick={onNoteClick}><%s /><Jump /></div>
}
function Jump() { return <button data-jump="top">Top</button> }`
	assertImportedContext(t, strings.ReplaceAll(source, "%s", "InfoIcon"), map[string]string{}, true)
	assertImportedContext(t, strings.ReplaceAll(source, "%s", "InfoRow"), map[string]string{}, false)
}

func TestClassThatAnAngularTemplateBinds(t *testing.T) {
	const script = `export class RowComponent {
  html = '<button class="save">Save</button>';
  pick(event: MouseEvent) { const hit = (event.target as HTMLElement).closest('.save'); if (hit) this.run(hit.id); }
}`
	const markup = `<div (click)="pick($event)"><p>Line</p><section [innerHTML]="html"></section></div>`
	assertAngularContext(t, markup, script, true)
	assertAngularContext(t, strings.Replace(markup, "<p>", `<p [class.save]="ready">`, 1), script, false)
}

func TestEmptyFieldThatGetsItsFunctionLater(t *testing.T) {
	const markup = `<div (click)="onTouched()">Touch</div>`
	for script, contextual := range map[string]bool{
		`export class RowComponent { onTouched() {} }`:                                                       true,
		`export class RowComponent { onTouched = () => {}; }`:                                                true,
		`export class RowComponent { @Input() onTouched = () => {}; }`:                                       false,
		`export class RowComponent { onTouched = () => {}; registerOnTouched(fn) { this.onTouched = fn; } }`: false,
		`export abstract class RowComponent { onTouched() {} }`:                                              false,
	} {
		assertAngularContext(t, markup, script, contextual)
	}
}

func TestClickThatLowersAStateToDoSomething(t *testing.T) {
	const page = `function Player({ track, play }) {
  return <div onClick={() => setMenuOpen(false)}>
    <button type="button" onClick={play}>Play</button>
    <button type="button" onClick={track.next}>Next</button>
    <input value={track.name} />
  </div>
}`
	variants(t, page, map[string]string{
		"setMenuOpen(false)":        "setMinimized(false)",
		"setMenuOpen(":              "setMuted(",
		"() => setMenuOpen(":        "() => setTooltipsDisabled(",
		"() => setMenuOpen(false)}": "() => { track.liked = false }}",
		"=> setMenuOpen(false)":     "=> closeAccount(track)",
	}, jsxPage)
	variants(t, `function Board({ cards }) {
  return <div onClick={(event) => { if (event.target === event.currentTarget) dispatch({ type: 'select', selected: null }) }}><Cards cards={cards} /></div>
}`, map[string]string{"'select'": "'deleteAll'"}, jsxPage)
}

func assertAngularContext(t *testing.T, markup, script string, contextual bool) {
	t.Helper()
	const file = "/app/row.component.html"
	files := vfstest.FromMap(map[string]string{file: markup, "/app/row.component.ts": script}, true)
	document := template.TemplateDocument(file, markup, template.DialectAngular, nil)
	for _, finding := range corerules.CheckMarkupInFileSystem(files, document) {
		if finding.RuleID() != "a11y-clickable-non-interactive" {
			continue
		}
		if _, found := finding.Get("contextualReason"); found != contextual {
			t.Errorf("%s: contextual=%v, want %v", script, found, contextual)
		}
		return
	}
	t.Errorf("missing clickable finding for %s", markup)
}
