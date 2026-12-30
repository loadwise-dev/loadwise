package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestNativeButtonWhoseClickReachesTheRow(t *testing.T) {
	const swipe = "function Swipe({ children, className }) {\n  return (\n    <><i aria-hidden>Trash</i><div className={className}>{children}</div></>\n  );\n}\n"
	const button = `<button type="button" tabIndex={order}>{mail.subject}</button>`
	row := func(helper, handler, content string) string {
		return helper + "const Row = ({ mail, order, open }) => <div className=\"row\" onClick={" + handler + "}>" + content + "</div>;\n" +
			"export const List = ({ mails, at }) => <ul>{mails.map((mail, index) => <Row key={mail.id} mail={mail} order={index === at ? 0 : -1} />)}</ul>;\n"
	}
	const act = "(event) => { if (event.shiftKey) { pick(mail.id); return; } open(mail); }"
	const styled = `<button style={{ backgroundImage: image }} aria-label={mail.subject} />`
	expectControls(t, "/r/row.tsx", template.DialectHTML, []controlCase{
		{"roving order", row("", act, button), true},
		{"behind a component that only lays out", row(swipe, act, "<Swipe>"+button+"</Swipe>"), true},
		{"behind an unknown component", row("", act, "<Swipe>"+button+"</Swipe>"), false},
		{"behind a component that may draw nothing", row("function Swipe({ children, ready }) {\n  return <div>{ready && children}</div>;\n}\n", act, "<Swipe>"+button+"</Swipe>"), false},
		{"behind a component that keeps clicks", row("function Swipe({ children }) {\n  return <div onClick={(event) => event.stopPropagation()}>{children}</div>;\n}\n", act, "<Swipe>"+button+"</Swipe>"), false},
		{"computed look", row("", act, styled), true},
		{"computed look without a name", row("", act, `<button style={{ backgroundImage: image }} />`), false},
		{"look that may hide it", row("", act, `<button style={{ display: ready ? 'block' : 'none' }} aria-label="Open" />`), false},
		{"never in the order", row("", act, `<button type="button" tabIndex={-1}>{mail.subject}</button>`), false},
		{"handler of its own", row("", act, `<button type="button" tabIndex={order} onClick={() => star(mail)}>Star</button>`), false},
		{"shown at times", row("", act, "{mail.unread && "+button+"}"), false},
		{"submits a form", row("", act, `<form><button tabIndex={order}>Send</button></form>`), false},
		{"needs the place of the click", row("", "(event) => seek(event.clientX)", button), false},
		{"hands the click to code that needs its place", row("const at = (event) => event.clientX;\n", "(event) => seek(event)", button), false},
	})
}

func TestSelectionRowNeedsAReachableCheckbox(t *testing.T) {
	const prefix = `export const Card = ({ selected, handleSelect }) => `
	card := func(content string) string {
		return `<div onClick={() => handleSelect()}>` + content + `<label htmlFor="event">Event type</label></div>`
	}
	row := func(content string) string { return prefix + card(content) }
	const box = `<input id="event" type="checkbox" checked={selected} />`
	expectControls(t, "/r/card.tsx", template.DialectHTML, []controlCase{
		{"native activation bubbles", row(box), true},
		{"negative zero", row(`<input type="checkbox" checked={selected} tabIndex={-0} />`), true},
		{"negative tab order", row(`<input type="checkbox" checked={selected} tabIndex={-2} />`), false},
		{"inert checkbox", row(`<input type="checkbox" checked={selected} inert />`), false},
		{"inert ancestor", row(`<section inert>` + box + `</section>`), false},
		{"hidden ancestor", row(`<section hidden>` + box + `</section>`), false},
		{"disabled group", row(`<fieldset disabled>` + box + `</fieldset>`), false},
		{"row in disabled group", prefix + `<fieldset disabled>` + card(box) + `</fieldset>`, false},
		{"row in first legend", prefix + `<fieldset disabled><legend>` + card(box) + `</legend></fieldset>`, true},
		{"first legend", row(`<fieldset disabled><legend>` + box + `</legend></fieldset>`), true},
		{"second legend", row(`<fieldset disabled><legend>Name</legend><legend>` + box + `</legend></fieldset>`), false},
		{"closed details", row(`<details><summary>Event</summary>` + box + `</details>`), false},
		{"open details", row(`<details open><summary>Event</summary>` + box + `</details>`), true},
		{"ancestor not tabbable", row(`<section tabIndex={-1}>` + box + `</section>`), true},
	})
}

func TestNativeCheckboxWhoseClickReachesTheElement(t *testing.T) {
	toggle := func(handler, content string) string {
		return "<script>export let onClick; export let checked;</script>\n<div class=\"toggle\" on:click={" + handler + "}>" + content + "</div>"
	}
	const box = `<input type="checkbox" value={checked} tabindex="0" />`
	expectControls(t, "/app/Toggle.svelte", template.DialectSvelte, []controlCase{
		{"all the element holds", toggle("onClick", box), true},
		{"beside other content", toggle("onClick", box+"<p>Open the report</p>"), false},
		{"beside content, with no use of its own", toggle("onClick", `<input type="checkbox" /><p>Open the report</p>`), true},
		{"text field", toggle("onClick", `<input type="text" value={checked} />`), false},
		{"handler of its own", toggle("onClick", `<input type="checkbox" on:change={save} />`), false},
		{"operated by other code", toggle("onClick", `<input type="checkbox" bind:this={field} />`), false},
		{"disabled", toggle("onClick", `<input type="checkbox" disabled />`), false},
		{"out of the order", toggle("onClick", `<input type="checkbox" tabindex="-1" />`), false},
		{"handler that looks at the target", toggle("(event) => event.target.matches('p') && open()", `<input type="checkbox" /><p>Open</p>`), false},
	})
}

func TestButtonWhoseClickTheHandlerMayIgnore(t *testing.T) {
	row := func(handler, content string) string {
		return "export const Row = ({ mail, order, open, openRow }) => <div className=\"row\" onClick={" + handler + "}>" + content + "</div>;\nexport const List = () => <Row order={at ? 0 : -1} />;\n"
	}
	const button = `<button type="button" tabIndex={order}>{mail.subject}</button>`
	expectControls(t, "/r/row.tsx", template.DialectHTML, []controlCase{
		{"plain call", row("() => open(mail)", button), true},
		{"handler from the owner", row("openRow", button), false},
		{"event handed to imported code", row("(event) => openRow(mail, event)", button), false},
		{"closest button", row("(event) => { if (event.target.closest('button')) return; open(mail); }", button), false},
		{"closest data", row("(event) => { if (event.target.closest('[data-action]')) return; open(mail); }", `<button type="button" data-action tabIndex={order}>Star</button>`), false},
		{"helper", "const isControl = (event) => !!event.target.closest('button');\n" + row("(event) => { if (isControl(event)) return; open(mail); }", button), false},
		{"detail", row("(event) => { if (event.detail === 2) open(mail); }", button), false},
		{"detail none", row("(event) => { if (!event.detail) return; open(mail); }", button), false},
		{"pointer type", row("(event) => { if (event.nativeEvent.pointerType !== 'mouse') return; open(mail); }", button), false},
		{"default prevented", row("(event) => { if (event.defaultPrevented) return; open(mail); }", button), true},
		{"menu button", row("() => open(mail)", `<button type="button" aria-haspopup="menu" tabIndex={order}>More</button>`), false},
		{"button with a ref", row("() => open(mail)", `<button type="button" ref={starRef} tabIndex={order}>Star</button>`), false},
		{"capture handler", row("() => open(mail)", `<button type="button" onClickCapture={star} tabIndex={order}>Star</button>`), false},
		{"nested stop", row("() => open(mail)", `<div onClick={(event) => event.stopPropagation()}>`+button+`</div>`), false},
		{"current target of data", row("(event) => { if (event.target.dataset.open) open(mail); }", button), false},
	})
}
