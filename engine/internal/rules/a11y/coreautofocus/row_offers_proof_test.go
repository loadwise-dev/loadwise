package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestRowLinkThatDoesSomethingElse(t *testing.T) {
	variants(t, `function Row() {
  const open = (row) => {
    router.push(link(row))
  }
  return <li onClick={() => open(item)}><a href={link(item)} onClick={(event) => { event.stopPropagation() }}>open</a></li>
}`, map[string]string{
		"{ event.stopPropagation() }": "{ event.stopPropagation(); event.preventDefault(); preview() }",
	}, jsxPage)
}

func TestRowLinkOfAnotherItem(t *testing.T) {
	variants(t, `function Name({ href }) { return <Link to={href}>name</Link> }
function List() {
  const open = () => {
    navigate(link(item))
  }
  return <ul>{items.map((entry) => <li onClick={open}><Name href={link(item)} /></li>)}</ul>
}`, map[string]string{"items.map((entry)": "items.map((item)"}, jsxPage)
}

func TestComponentLinkThatMayBeMissing(t *testing.T) {
	const source = `function Name({ href, editing }) {
  const label = editing ? 'edit' : 'view'
  return <p title={label}>{href ? <Link to={href} className="overflow-hidden">name</Link> : null}</p>
}
function Row({ href }) { return <div><div onClick={() => navigate(href)}><Name href={href} /></div></div> }`
	variants(t, source, map[string]string{
		"{href ? <Link":        "{!editing ? <Link",
		"{href ?":              "{href && !editing ?",
		"  return <p":          "  if (editing) return <input aria-label=\"name\" />\n  return <p",
		"  return <p title":    "  return editing ? <input aria-label=\"name\" /> : <p title",
		"<Link to":             "<Link tabIndex={-1} to",
		`"overflow-hidden"`:    `"hidden"`,
		"  const label":        "  href = elsewhere\n  const label",
		"<p title={label}>{hr": "<Show when={editing}>{hr",
	}, jsxPage)
}

func TestTableRowNavigatesWhereItsColumnLinks(t *testing.T) {
	const markup = `<table mat-table>
  <ng-container matColumnDef="number">
    <td mat-cell *matCellDef="let order"><a [routerLink]="link(order)" (click)="$event.stopPropagation()">{{ order.number }}</a></td>
  </ng-container>
  <tr mat-row *matRowDef="let order; columns: columns" (click)="open(order)"></tr>
</table>`
	const script = `export class Orders {
  readonly columns: string[] = ['number', 'date'];
  open(order: Order): void {
    void this.router.navigate(this.link(order));
  }
}`
	check := func(markup, script string, contextual bool) {
		t.Helper()
		document := template.TemplateDocument("/r/orders.html", markup, template.DialectAngular, nil)
		files := vfstest.FromMap(map[string]string{"/r/orders.html": markup, "/r/orders.ts": script}, true)
		for _, finding := range corerules.CheckMarkupInFileSystem(files, document) {
			if finding.RuleID() != "a11y-clickable-non-interactive" {
				continue
			}
			if _, found := finding.Get("contextualReason"); found != contextual {
				t.Errorf("contextual=%v, want %v for %s\n%s", found, contextual, markup, script)
			}
			return
		}
		t.Errorf("missing clickable finding for %s", markup)
	}
	check(markup, script, true)
	check(strings.Replace(markup, "columns: columns", "columns: ['number']", 1), script, true)
	for from, to := range map[string]string{
		"= ['number', 'date'];":         "= ['date']; readonly sorted = 'number';",
		"'date'];":                      "'date'];\n  narrow() { this.columns = ['date'] }",
		"= ['number', 'date']":          "= small ? ['date'] : ['number', 'date']",
		"navigate(this.link(order));":   "navigate(this.link(order)); this.select(order);",
		"navigate(this.link(order));\n": "navigate(this.edit(order));\n",
	} {
		check(markup, strings.Replace(script, from, to, 1), false)
	}
	check(strings.Replace(markup, "<a ", `<a tabindex="-1" `, 1), script, false)
	check(strings.Replace(markup, "  <tr mat-row", "</table>\n<table mat-table>\n  <tr mat-row", 1), script, false)
}

func TestRadioIsNotToggled(t *testing.T) {
	variants(t, `function Choice() { return <div><div onClick={(event) => { if (locked || event.target.closest('button')) return; onChange(!on) }}><Switch disabled={locked} checked={on} onChange={onChange} /></div></div> }`, map[string]string{
		"<Switch":             "<Radio",
		"onChange={onChange}": "readOnly onChange={onChange}",
	}, jsxPage)
}

func TestHandlerOpensALinkTheKeyboardCannotReach(t *testing.T) {
	const source = `function Cell() {
  const open = (event) => {
    const anchor = event.currentTarget.querySelector('a')
    if (anchor) { window.open(anchor.href) }
  }
  return <div onClick={open}><b><a href={page}>open</a></b></div>
}`
	variants(t, source, map[string]string{
		"<a href":                  "<a tabIndex={-1} href",
		"event.currentTarget.q":    "document.q",
		"window.open(anchor.href)": "window.open(anchor.href + '/edit')",
		"if (anchor) {":            "if (anchor) { last.current = anchor.href;",
		"<b>":                      "<b hidden>",
	}, jsxPage)
}

func TestClickThatALinkDoesNotSend(t *testing.T) {
	const source = `<template><div><div @click="choose(field)"><a href="#">name</a><b>*</b></div></div></template>`
	variants(t, source, map[string]string{"@click=": "@click.self=", `href="#"`: `href="#details"`}, vuePage)
	variants(t, source, map[string]string{"@click=": "@click.ctrl="}, vuePage)
}

func TestNavigationCallbackAroundMoreThanLinks(t *testing.T) {
	variants(t, `function Menu({ onNavigate }) { return <nav><div onClick={() => onNavigate?.()}><Item href="/a" /></div></nav> }
function Item({ href, small }) {
  const link = (
    <Link
      href={href}
    >a</Link>
  )
  if (small) return <b>{link}</b>
  return link
}`, map[string]string{
		"onNavigate?.()}":    "onSelect?.()}",
		`<Item href="/a" />`: `<Item href="/a" onClick={(event) => event.stopPropagation()} />`,
		"<Item":              "Go <Item",
		"/></div>":           "/> Go</div>",
		"link = (":           "return !locked && <Link",
	}, jsxPage)
}

func TestKeyedChildLeavesOutPartOfTheClick(t *testing.T) {
	const source = `function Sidebar() {
  const click = (event, id) => {
    const row = rows.get(id)
    if (row) row.focus()
    activate(id)
  }
  const keys = (event, id) => {
    if (event.key !== 'Enter' && event.key !== ' ') return
    activate(id)
  }
  return <div onClick={(event) => click(event, project.id)}>
    <div role="button" tabIndex={0} onKeyDown={(event) => keys(event, project.id)}>name</div>
  </div>
}`
	variants(t, source, map[string]string{"if (row) row.focus()": "expand(id)"}, jsxPage)
}

func TestTwinButtonForAnotherItem(t *testing.T) {
	const source = `function Row() {
  const pick = (event) => {
    choose(event.shiftKey)
  }
  return <div>
    {renaming ? <input aria-label="name" /> : <button type="button" data-id="a" onClick={pick}>A</button>}
    {!renaming && <span data-testid="b" onClick={pick}>B</span>}
  </div>
}`
	variants(t, source, map[string]string{"event.shiftKey": "event.currentTarget.dataset.id"}, jsxPage)
	variants(t, strings.Replace(source, "const pick =", "const other =", 1), map[string]string{"data-testid": "data-id"}, jsxPage)
	variants(t, `function Bar({ run, items }) {
  return <div>
    {ready ? <button type="button" onClick={run}>all</button> : <button type="button" onClick={run}>none</button>}
    <p><span onClick={run}>one</span></p>
  </div>
}`, map[string]string{"<span onClick={run}>one</span>": "{items.map(({ run }) => <span onClick={run}>one</span>)}"}, jsxPage)
}

func TestTwinButtonAfterAColonInText(t *testing.T) {
	assertClickContext(t, jsxPage(`function Row() {
  return <div>
    {editing ? <p>Title: <button type="button" onClick={choose}>edit</button></p> : null}
    {!editing && <span onClick={choose}>now</span>}
  </div>
}`), false)
}
