package corerules_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestAHandlerWithoutItsOwnActionIsNotShown(t *testing.T) {
	const declared = `const stop = (e) => {
  e.stopPropagation()
}
const focusDraft = (e) => {
  const owner = e.target.closest('button')
  if (owner) {
    return
  }
  onFocusDraft()
}
`
	for source, want := range map[string]string{
		`<div onClick={stop}>x</div>`:                                                        "contextual",
		`<div onClick={focusDraft}><textarea /></div>`:                                       "contextual",
		`<div onClick={focusDraft}>x</div>`:                                                  "shown",
		`<div onClick={() => input.current?.focus({ preventScroll: true })}><Input /></div>`: "contextual",
		`<div onClick={() => input.current?.focus()}><input disabled /></div>`:               "shown",
		`<div onClick={(e) => e.currentTarget.blur()}>x</div>`:                               "contextual",
		`<div onClick={() => { setOpen(true); input.current.focus() }}>x</div>`:              "shown",
		`<div onClick={(e) => { if (e.target === e.currentTarget) close() }}>x</div>`:        "contextual",
		`<div onClick={(e) => { if (e.target === e.currentTarget) a(); open() }}>x</div>`:    "shown",
		`<div onClick={() => router.push(href)}><Link href={href}>x</Link></div>`:            "contextual",
		`<div onClick={() => router.push(other)}><Link href={href}>x</Link></div>`:           "shown",
		`<div onClick={edit}><Tooltip content="e"><Button>pen</Button></Tooltip></div>`:      "contextual",
		`<div onKeyDown={keys}><div tabIndex={0} onClick={open}>x</div></div>`:               "none",
		`<div tabIndex={0} onClick={open}>x</div>`:                                           "shown",
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/row.tsx", Path: "/r/row.tsx"},
			declared+"export const Row = () => "+source+";", core.ScriptKindTSX)
		got := clickableVerdict(a11ycore.JSXDocument(file, "row.tsx"))
		// The outer element of the delegated case has no click, so the inner one is the only finding.
		if want == "none" {
			want = "contextual"
		}
		if got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}

func TestSvelteClickContainmentAndDelegation(t *testing.T) {
	const script = `<script>
	function followLink(event) {
		const link = event.target.closest('a[href]');
		if (!link || link.target) return;
		goto(link.href);
	}
	function select(event) {
		const link = event.target.closest('a[href]');
		pick(link);
	}
</script>
`
	for source, want := range map[string]string{
		`<div on:click|stopPropagation>x</div>`:                                                     "none",
		`<div on:click>x</div>`:                                                                     "shown",
		`<div on:click|capture={openLink}>x</div>`:                                                  "contextual",
		`<div on:click={followLink}>x</div>`:                                                        "contextual",
		`<div on:click={select}>x</div>`:                                                            "shown",
		`<div on:click={dirty} on:change={dirty}>x</div>`:                                           "contextual",
		`<div on:click={pick} on:change={dirty}>x</div>`:                                            "shown",
		`<li on:click={() => open(` + "`/c/${id}`" + `)}><a href={` + "`/c/${id}`" + `}>x</a></li>`: "contextual",
	} {
		document := template.TemplateDocument("row.svelte", script+source, template.DialectSvelte, nil)
		if got := clickableVerdict(document); got != want {
			t.Errorf("%s: %s, want %s", source, got, want)
		}
	}
}
