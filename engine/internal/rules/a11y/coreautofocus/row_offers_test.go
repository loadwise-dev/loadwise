package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// variants checks the source as written, where the click is redundant, and each change that keeps it reported.
func variants(t *testing.T, source string, changes map[string]string, document func(string) *template.MarkupDocument) {
	t.Helper()
	assertClickContext(t, document(source), true)
	for from, to := range changes {
		changed := strings.Replace(source, from, to, 1)
		if changed == source {
			t.Fatalf("%q is not in the source", from)
		}
		t.Run(from+" -> "+to, func(t *testing.T) { assertClickContext(t, document(changed), false) })
	}
}

func jsxPage(source string) *template.MarkupDocument {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"}, source, core.ScriptKindTSX)
	return a11ycore.JSXDocument(file, "row.tsx")
}

func vuePage(source string) *template.MarkupDocument {
	return template.TemplateDocument("Row.vue", source, template.DialectVue, nil)
}

func TestRowNavigatesWhereItsLinkLeads(t *testing.T) {
	const source = `function Name({ href }) { return <p>{href ? <Link to={href}>name</Link> : null}</p> }
function Table({ href }) {
  return <table><tbody><tr onClick={event => { if (!event.target.closest('a,button')) navigate(href); }}><td><Name href={href} /></td></tr></tbody></table>
}`
	variants(t, source, map[string]string{
		"navigate(href)":       "navigate(other)",
		"navigate(href); }":    "navigate(href); select(); }",
		"<Name href={href} />": "<Name href={other} />",
		"<Link to={href}>":     "<Link to={elsewhere}>",
		"<td>":                 "<td hidden>",
	}, jsxPage)
	variants(t, `function Row() {
  const open = (row) => {
    router.push(link(row))
  }
  return <li onClick={() => open(item)}><a href={link(item)}>open</a></li>
}`, map[string]string{
		"<a href={link(item)}>":   "<a href={link(other)}>",
		"<a ":                     "<a tabIndex={-1} ",
		"push(link(row))":         "push(link(row), state)",
		"<a href={link(item)}>op": "{ready && <a href={link(item)}>ready</a>}<b>op",
	}, jsxPage)
}

func TestRowClicksItsOwnControl(t *testing.T) {
	const source = `function Row() {
  return <ul><li onClick={(event) => {
    const target = event.target as HTMLElement
    if (target.closest('button, a'))
      return
    event.currentTarget.querySelector<HTMLButtonElement>('.open')?.click()
  }}><button type="button" className="open" onClick={choose}>Name</button></li></ul>
}`
	variants(t, source, map[string]string{
		`className="open"`: `className="other"`,
		"<button ":         "<button disabled ",
		"?.click()":        "?.click()\n    track()",
	}, jsxPage)
}

func TestRowRepeatsItsSwitch(t *testing.T) {
	const source = `function Toggle(props) {
  return <div onClick={(event) => { if (event.target.closest("button")) return; props.onChange(!props.on) }}>
    <Switch checked={props.on} onCheckedChange={props.onChange} />
  </div>
}`
	variants(t, source, map[string]string{
		"checked={props.on}":               "checked={props.other}",
		"onCheckedChange={props.onChange}": "onCheckedChange={props.other}",
		"<Switch ":                         "<Switch disabled={props.locked} ",
		"<Switch":                          "<Picture",
	}, jsxPage)
}

func TestInjectedHtmlOnlyOpensItsLink(t *testing.T) {
	const source = `function Cell() {
  const open = (event) => {
    const anchor = event.target.querySelector('a')
    if (anchor) { window.open(anchor.getAttribute('href')) }
  }
  return <div onClick={open} dangerouslySetInnerHTML={{ __html: html }} />
}`
	variants(t, source, map[string]string{
		"if (anchor) {": "select()\n    if (anchor) {",
		"window.open(":  "preview(",
		" dangerouslySetInnerHTML={{ __html: html }}": "",
	}, jsxPage)
}

func TestLinkClickReachesItsWrapper(t *testing.T) {
	variants(t, `<template><div><div @click.prevent="choose(field)"><li><a href="/field">{{ field.name }}</a></li></div></div></template>`, map[string]string{
		"@click.prevent":       "@click",
		"<li>":                 "<li @click.stop>",
		"<a ":                  "<a @click.stop=\"noop\" ",
		"{{ field.name }}</a>": "</a>",
	}, vuePage)
	variants(t, `function Menu() { return <nav><div onClick={onNavigate}><Item href="/a" /></div></nav> }
function Item({ href }) { return <Link href={href}>a</Link> }`, map[string]string{
		"onClick={onNavigate}":       "onClick={select}",
		`<Item href="/a" />`:         `<Item href="/a" /><span>more</span>`,
		"<Link href={href}>a</Link>": "<span>{href}</span>",
		"<div ":                      `<div className="fixed inset-0" `,
	}, jsxPage)
}

func TestKeyedChildRunsTheSameCall(t *testing.T) {
	const source = `function Sidebar() {
  const click = (event, id) => {
    if (ignore(event)) return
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
	variants(t, source, map[string]string{
		"tabIndex={0}":                            "tabIndex={-1}",
		"keys(event, project.id)}":                "keys(event, other.id)}",
		"return\n    activate(id)\n  }\n  return": "return\n    rename(id)\n  }\n  return",
	}, jsxPage)
}

func TestTwinButtonUnderTheSameCondition(t *testing.T) {
	const source = `function Row() {
  return <div>
    {renaming ? <input aria-label="name" /> : <button type="button" {...(many ? { role: "checkbox", "aria-checked": on } : {})} onClick={choose}>Name</button>}
    {!renaming && <span onClick={choose}><time>now</time></span>}
  </div>
}`
	variants(t, source, map[string]string{
		"{!renaming && <span":   "{<span",
		"{renaming ?":           "{locked ?",
		"onClick={choose}>Name": "onClick={other}>Name",
		`role: "checkbox",`:     `tabIndex: -1,`,
		"<span onClick":         `<span className="absolute inset-0" onClick`,
	}, jsxPage)
}

func TestTwinButtonInBothBranches(t *testing.T) {
	const source = `function Overlay() {
  return <div>
    {target ? (<>
      <button type="button" aria-label="next" onClick={advance} />
    </>) : (
      <button type="button" aria-label="next" onClick={advance} style={{ backgroundColor: SHADE }} />
    )}
    <div onClick={advance}><p>text</p></div>
  </div>
}`
	variants(t, source, map[string]string{
		"backgroundColor: SHADE": "display: shade",
		") : (":                  ") : ready && (",
	}, jsxPage)
}
