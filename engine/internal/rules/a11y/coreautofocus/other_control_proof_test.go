package coreautofocus_test

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type controlCase struct {
	name, source string
	contextual   bool
}

func expectControls(t *testing.T, file string, dialect template.TemplateDialect, cases []controlCase) {
	t.Helper()
	for _, test := range cases {
		found, reason := clickFinding(t, file, test.source, dialect)
		if !found || (reason != "") != test.contextual {
			t.Errorf("%s: found=%t reason=%q, want contextual=%t", test.name, found, reason, test.contextual)
		}
	}
}

func TestVueControlInsideMustKeepItsOwnClick(t *testing.T) {
	page := func(attributes, inner, after string) string {
		return `<template><section><div ` + attributes + `>` + inner + `</div>` + after + `</section></template>`
	}
	const flip, later = `enabled = !enabled`, `<p @click.stop="other()">Later</p>`
	expectControls(t, "/app/env.vue", template.DialectVue, []controlCase{
		{"a later element stops its click", page(`@click="`+flip+`"`, `<button @click="`+flip+`">On</button>`, later), false},
		{"the element only stops its own click", page(`@click.stop="`+flip+`"`, `<button @click="`+flip+`">On</button>`, ""), false},
		{"the checkbox click reaches the element", page(`@click="`+flip+`"`, `<input type="checkbox" v-model="enabled">`, later), false},
		{"a wrapper keeps the click", page(`@click="`+flip+`"`, `<span @click.stop><button @click="`+flip+`">On</button></span>`, ""), true},
		{"button beside", page(`@click="`+flip+`"`, "Card", `<button @click="`+flip+`">On</button>`), true},
		{"right button only", page(`@click="`+flip+`"`, "Card", `<button @click.right="`+flip+`">On</button>`), false},
		{"with Control only", page(`@click="`+flip+`"`, "Card", `<button @click.ctrl="`+flip+`">On</button>`), false},
		{"in a closed dialog", page(`@click="`+flip+`"`, "Card", `<dialog><button @click="`+flip+`">On</button></dialog>`), false},
		{"inert", page(`@click="`+flip+`"`, "Card", `<p inert><button @click="`+flip+`">On</button></p>`), false},
		{"either condition", page(`@click="if (a || b && c) { enabled = true }"`, "Card", `<button v-if="c" @click="`+flip+`">On</button>`), false},
		{"both conditions", page(`@click="if (a && c) { enabled = true }"`, "Card", `<button v-if="c" @click="`+flip+`">On</button>`), true},
		{"unproven condition", page(`@click="`+flip+`"`, "Card", `<button v-if="admin" @click="`+flip+`">On</button>`), false},
	})
}

func TestReactControlThatSetsTheSameState(t *testing.T) {
	page := func(click, inner, after string) string {
		return `const Card = ({ rows, admin }) => { const [open, setOpen] = useState(false); return <section><div onClick={` + click + `}>` + inner + `</div>` + after + `</section>; };`
	}
	const toggle = `<button onClick={() => setOpen(!open)}>Toggle</button>`
	expectControls(t, "/r/row.tsx", template.DialectHTML, []controlCase{
		{"beside", page(`() => setOpen(true)`, "Card", toggle), true},
		{"updater", page(`() => setOpen(true)`, "Card", `<button onClick={() => setOpen((was) => !was)}>Toggle</button>`), true},
		{"other setter", page(`() => setOpen(true)`, "Card", `<button onClick={() => setPinned(!pinned)}>Pin</button>`), false},
		{"only for some", page(`() => setOpen(true)`, "Card", `{admin && `+toggle+`}`), false},
		{"another variable of the same name", page(`() => setOpen(true)`, "Card", `{rows.map((open) => `+toggle+`)}`), false},
		{"does more", page(`() => { setOpen(true); track(); }`, "Card", toggle), false},
	})
}

func TestSvelteModifierOnTheWrapper(t *testing.T) {
	page := func(click string) string {
		return "<script>\nfunction pick(item) {\n  checked[item.id] = !checked[item.id]\n}\n</script>\n<div " + click + `={() => pick(item)}><input type="checkbox" checked={checked[item.id]}></div>`
	}
	expectControls(t, "/app/list.svelte", template.DialectSvelte, []controlCase{
		{"plain", page("on:click"), true},
		{"only its own clicks", page("on:click|self"), false},
	})
}

func TestChoiceComponentOfTheProjectMustRenderAnInput(t *testing.T) {
	const page = `
const List = ({ rows }) => {
  const pick = (id) => {
    setChecked(checked.has(id) ? without(checked, id) : new Set([...checked, id]));
  };
  return <div onClick={() => pick(row)}><Checkbox checked={checked.has(row)} /></div>;
};`
	const input = `<input type="checkbox" checked={checked} onChange={(e) => onChange?.(e.target.checked)} />`
	component := func(body string) string {
		return "const Checkbox = ({ checked, onChange }) => {\n  return (" + body + ");\n};\nexport default Checkbox;\n"
	}
	for _, test := range []struct {
		name, module, code string
		contextual         bool
	}{
		{"native input", "./Checkbox", component("<label>" + input + "</label>"), true},
		{"picture", "./Checkbox", component(`<span className="box">{checked && <Tick />}</span>`), false},
		{"keeps its click", "./Checkbox", component(`<label onClick={(e) => e.stopPropagation()}>` + input + "</label>"), false},
		{"input for some", "./Checkbox", component("<label>{onChange ? " + input + " : <Tick />}</label>"), false},
		{"no Tab stop", "./Checkbox", component("<label>" + strings.Replace(input, "<input", "<input tabIndex={-1}", 1) + "</label>"), false},
		{"unread alias", "@/ui/Checkbox", component(input), false},
		{"declared package", "antd", "", true},
	} {
		source := "import Checkbox from '" + test.module + "';\n" + page
		files := map[string]string{"/r/row.tsx": source, "/r/Checkbox.tsx": test.code, "/r/package.json": `{"dependencies":{"antd":"5.0.0"}}`}
		parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"}, source, core.ScriptKindTSX)
		document := a11ycore.JSXDocument(parsed, "row.tsx")
		document.SourcePath = "/r/row.tsx"
		reason, found := "", false
		for _, finding := range corerules.CheckMarkupInFileSystem(vfstest.FromMap(files, true), document) {
			if finding.RuleID() == "a11y-clickable-non-interactive" {
				found, reason = true, finding.String("contextualReason")
			}
		}
		if !found || (reason != "") != test.contextual {
			t.Errorf("%s: found=%t reason=%q, want contextual=%t", test.name, found, reason, test.contextual)
		}
	}
}

func TestLinkButtonMustBeALink(t *testing.T) {
	page := func(name, declaration string) string {
		return declaration + "\nexport const Card = ({ zapUrl }) => <div onClick={() => openWindow(zapUrl)}><p>Swap</p><" + name + " href={zapUrl} /></div>;"
	}
	expectControls(t, "/r/row.tsx", template.DialectHTML, []controlCase{
		{"imported", page("LinkButton", "import { LinkButton } from './LinkButton';"), true},
		{"copies the address", page("CopyLinkButton", "import { CopyLinkButton } from './CopyLinkButton';"), false},
		{"declared as a button", page("LinkButton", "function LinkButton({ href }) {\n  return <button onClick={() => openWindow(href)}>Open</button>;\n}"), true},
		{"declared as a picture", page("LinkButton", "function LinkButton({ href }) {\n  return <span title={href}>Open</span>;\n}"), false},
		{"short picture", page("LinkButton", "const LinkButton = ({ href }) => <span title={href}>Open</span>;\nfunction Other() {\n  return <button>Save</button>;\n}"), false},
		{"styled block", page("LinkButton", "const LinkButton = styled.div`\n  color: red;\n`;\nfunction Other() {\n  return <button>Save</button>;\n}"), false},
	})
}

func TestLongListBesideAToggleStaysFast(t *testing.T) {
	const rows = 3000
	source := "<script>let isOpen = false;</script>\n<section>" + strings.Repeat("{#if ready}<div on:click={() => { isOpen = true; }}>Row</div>{/if}\n", rows) +
		"{#if admin}<button on:click={() => { isOpen = !isOpen; }}>Toggle</button>{/if}</section>"
	started := time.Now()
	found, reason := clickFinding(t, "/app/list.svelte", source, template.DialectSvelte)
	if !found || reason != "" {
		t.Errorf("found=%t reason=%q", found, reason)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("%d rows took %s", rows, elapsed)
	}
}

func TestPlainTemplateControlThatSetsTheSameState(t *testing.T) {
	const toggle = `<button type="button" @click="open = !open">Toggle</button>`
	page := func(before, after string) string {
		return `<section x-data="{ open: false }"><div ` + before + `>Card</div>` + after + `</section>`
	}
	const click, angular = `@click="open = true"`, `(click)="open = true"`
	expectControls(t, "/app/page.html", template.DialectHTML, []controlCase{
		{"beside", page(click, toggle), true},
		{"beside, closing on outside clicks", page(click+` @click.outside="open = false"`, toggle), true},
		{"state of its own", page(click, `<p x-data="{ open: false }">`+toggle+`</p>`), false},
		{"the element has state of its own", page(`x-data="{ open: false }" `+click, toggle), false},
		{"shown at times", page(click, `<p x-show="admin">`+toggle+`</p>`), false},
		{"server condition", page(click, `{% if admin %}`+toggle+`{% endif %}`), false},
	})
	expectControls(t, "/app/page.component.html", template.DialectAngular, []controlCase{
		{"angular", page(angular, `<button (click)="open = !open">Toggle</button>`), true},
		{"angular ngIf", page(angular, `<button *ngIf="admin" (click)="open = !open">Toggle</button>`), false},
		{"angular block", page(angular, `@if (admin) { <button (click)="open = !open">Toggle</button> }`), false},
	})
}
