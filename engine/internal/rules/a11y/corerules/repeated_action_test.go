package corerules_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestInlineHandlerThatCancelsTheClickIsContext(t *testing.T) {
	const page, react, vue = "/p/index.html", "/p/Form.tsx", "/p/Form.vue"
	html := func(attributes, script string) string {
		return `<html lang="en"><body><form action="/orders"><button ` + attributes + `>Add</button></form><script>` + script + `</script></body></html>`
	}
	angular := func(method string) map[string]string {
		return map[string]string{"/p/a.component.html": `<form (ngSubmit)="save()"><button (click)="add()">Add</button></form>`,
			"/p/a.component.ts": "export class A {\n  add(): boolean {\n    " + method + "\n  }\n}"}
	}
	expectExamples(t, "a11y-button-missing-type", []contextExample{
		{"ends in return false", page, html(`onclick="add(); return false;"`, ""), true},
		{"without a semicolon", page, html(`onclick="add();return false"`, ""), true},
		{"cancels as its last step", page, html(`onclick="add(); event.preventDefault()"`, ""), true},
		{"cancels only sometimes", page, html(`onclick="if (locked) { event.preventDefault(); } add()"`, ""), false},
		{"returns what a function returns", page, html(`onclick="return add()"`, "function add() { rows++; return false; }"), true},
		{"may return before", page, html(`onclick="if (locked) return true; add(); return false"`, ""), false},
		{"returns false only sometimes", page, html(`onclick="if (locked) { return false; } add()"`, ""), false},
		{"returns true", page, html(`onclick="add(); return true"`, ""), false},
		{"a jQuery handler that may be a comment or unused", page, html(`id="add" onclick="mark()"`, "if (legacy) { $('#add').click(function () { add(); return false; }); }"), false},
		{"only when not confirmed", page, html(`onclick="if (!confirm('Sure?')) return false;"`, ""), false},
		{"only while locked", page, html(`onclick="add(); if (locked) return false"`, ""), false},
		{"only in the other case", page, html(`onclick="if (ready) add(); else return false"`, ""), false},
		{"in a comment", page, html(`onclick="add(); // later; return false"`, ""), false},
		{"React ignores the result", react, component(`<form onSubmit={save}><button onClick={() => { add(); return false; }}>Add</button></form>`), false},
		{"Vue ignores the result", vue, `<template><form @submit="save"><button @click="add(); return false">Add</button></form></template>`, false},
	})
	expectContext(t, angular("this.rows++; return false;"), "/p/a.component.html", "a11y-button-missing-type", true)
	for _, method := range []string{"this.rows++; return true;", "this.rows++; if (this.locked) return false;", "if (!confirm('Sure?')) return false;",
		"if (this.ready) this.rows++; else return false;", "if (this.locked) { return; } return false;"} {
		expectContext(t, angular(method), "/p/a.component.html", "a11y-button-missing-type", false)
	}
}

func TestClickThatRepeatsAKeyboardActionIsContext(t *testing.T) {
	const card = `export function Card({ order }) {
  const history = useHistory();
  const openOrder = (orderId: string) => {
    history.push(routes.ORDER.path(orderId));
  };
  return <div onClick={() => openOrder(order.id)}><p>{order.note}</p><Link to={routes.ORDER.path(order.id)}>{order.name}</Link></div>;
}`
	const row = `<tr (click)="router.navigate(['/orders', order.id])"><td><a [routerLink]="['/orders', order.id]">Order</a></td></tr>`
	const tabs = `function Tab({ id, tab }) {
  const open = (id, tab) => {
    history.push(` + "`" + `/orders/${id}/${tab}` + "`" + `);
  };
  return <div onClick={() => open(tab, id)}><p>Order</p><Link to={` + "`" + `/orders/${tab}/${id}` + "`" + `}>Open</Link></div>;
}`
	const choice = `<div onClick={() => setKind(kind.id)}><input type="radio" id={kind.id} checked={kind.id === value} readOnly /><label htmlFor={kind.id}>{kind.name}</label></div>`
	const swatch = `<div><button [disabled]="locked" (click)="shown = !shown"></button><div (click)="locked ? null : (shown = !shown)">#ff0000</div></div>`
	const keys = `<table><td *matCellDef="let key"><mat-checkbox (click)="$event.stopPropagation()" (change)="$event ? selection.toggle(key) : null"></mat-checkbox></td>
<tr *matRowDef="let key" (click)="selection.toggle(key)"></tr></table>`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"a link to the route a function builds", "/p/Card.tsx", card, true},
		{"a link to another record", "/p/Card.tsx", strings.Replace(card, "path(order.id)}>", "path(order.parentId)}>", 1), false},
		{"a link to another route", "/p/Card.tsx", strings.Replace(card, "to={routes.ORDER", "to={routes.CUSTOMER", 1), false},
		{"a button to the same route", "/p/Card.tsx", strings.Replace(card, "<Link to={routes.ORDER.path(order.id)}>{order.name}</Link>", "<Button onClick={() => openOrder(order.id)} label={open} />", 1), true},
		{"a button that opens something else of the record", "/p/Card.tsx", component(`<div onClick={() => openOrder(order)}><p>Order</p><Button onClick={() => openMenu(order)}>More</Button></div>`), false},
		{"a card that also saves", "/p/Card.tsx", strings.Replace(card, "history.push", "markSeen(orderId);\n    history.push", 1), false},
		{"a card that opens only sometimes", "/p/Card.tsx", strings.Replace(card, "history.push", "if (ready) history.push", 1), false},
		{"a card that passes a state", "/p/Card.tsx", strings.Replace(card, "path(orderId))", "path(orderId), { edit: true })", 1), false},
		{"a link with a state", "/p/Card.tsx", strings.Replace(card, "<Link to", "<Link state={{ edit: true }} to", 1), false},
		{"a link in a hidden part", "/p/Card.tsx", strings.NewReplacer("<Link", "<div hidden><Link", "</Link>", "</Link></div>").Replace(card), false},
		{"a link that is not always there", "/p/Card.tsx", strings.NewReplacer("<Link", "{order.name && <Link", "</Link>", "</Link>}").Replace(card), false},
		{"a button to the route with a state", "/p/Go.tsx", component("<div onClick={() => navigate(`/orders/${order.id}`)}><p>Order</p><Button onClick={() => navigate(`/orders/${order.id}`, { state: { edit: true } })}>Edit</Button></div>"), false},
		{"two components that declare the same name", "/p/Card.tsx", "function Bill({ bill }) {\n  const openOrder = (id) => {\n    history.push(routes.ORDER.path(id));\n  };\n  return <p>{bill.name}</p>;\n}\n" + strings.Replace(card, "routes.ORDER.path(orderId)", "routes.EDIT.path(orderId)", 1), false},
		{"parameters that share the names of the arguments", "/p/Tabs.tsx", tabs, true},
		{"parameters in the other order", "/p/Tabs.tsx", strings.Replace(tabs, "to={`/orders/${tab}/${id}`}", "to={`/orders/${id}/${id}`}", 1), false},
		{"an Angular link to the same route", "/p/row.html", row, true},
		{"an Angular link to another route", "/p/row.html", strings.Replace(row, `routerLink]="['/orders'`, `routerLink]="['/bills'`, 1), false},
		{"a radio button that sends its click up", "/p/Kinds.tsx", component(choice), true},
		{"a radio button that is not always there", "/p/Kinds.tsx", component(strings.NewReplacer("<input", "{on && <input", "readOnly />", "readOnly />}").Replace(choice)), false},
		{"a disabled radio button", "/p/Kinds.tsx", component(strings.Replace(choice, "readOnly", "readOnly disabled={locked}", 1)), false},
		{"a radio button in a hidden part", "/p/Kinds.tsx", component(strings.NewReplacer("<input", "<span className=\"hidden\"><input", "readOnly />", "readOnly /></span>").Replace(choice)), false},
		{"a radio button in a component that may stop clicks", "/p/Kinds.tsx", component(strings.NewReplacer("<input", "<Tile><input", "readOnly />", "readOnly /></Tile>").Replace(choice)), false},
		{"a handler that looks at what was clicked", "/p/Kinds.tsx", component(strings.Replace(choice, "() => setKind(kind.id)", `(e) => { if (e.target.tagName !== "INPUT") setKind(kind.id); }`, 1)), false},
		{"a row in a block on one line with others", "/p/kinds.component.html", "<p>é</p>\n@if (ready) {<p>Kinds</p><div (click)=\"pick()\"><input type=\"radio\" [checked]=\"on\" (change)=\"note()\" />Kind</div>}", false},
		{"a closing tag in a comment of a row in a block", "/p/kinds.component.html", `@if (ready) {<div (click)="pick()"><!-- </div> --><input type="radio" [checked]="on" />Kind</div>}`, true},
		{"a condition inside a row in a block", "/p/kinds.component.html", `@if (ready) {<div (click)="pick()">@if (on) {<input type="radio" [checked]="on" />}Kind</div>}`, false},
		{"a radio button out of the Tab order", "/p/Kinds.tsx", component(strings.Replace(choice, "readOnly", "readOnly tabIndex={-1}", 1)), false},
		{"a checkbox in a row that opens a page", "/p/Kinds.tsx", component(`<div onClick={() => navigate(url)}><input type="checkbox" checked={on} readOnly />Order</div>`), false},
		{"a switch component whose click may not leave it", "/p/Rule.vue", `<template><div @click="rule.off = !rule.off"><Switch :model-value="!rule.off" /></div></template>`, false},
		{"a switch component with its own event", "/p/Rule.vue", `<template><div @click="rule.off = !rule.off"><Switch :model-value="rule.loud" @update:model-value="setLoud" /></div></template>`, false},
		{"a table with a checkbox column", "/p/keys.html", keys, true},
		{"a checkbox column for something else", "/p/keys.html", strings.Replace(keys, "? selection.toggle(key)", "? pinned.toggle(key)", 1), false},
		{"focus inside does the same", "/p/Stack.vue", `<template><div @click="open = true" @focusin="open = true"><a href="/x">x</a></div></template>`, true},
		{"nothing inside takes the focus", "/p/Stack.vue", `<template><div @click="open = true" @focusin="open = true"><p>x</p></div></template>`, false},
		{"focus inside does something else", "/p/Stack.vue", `<template><div @click="open = true" @focusin="seen = true"><a href="/x">x</a></div></template>`, false},
		{"the same handler over several lines", "/p/Mode.tsx", component("<div onClick={() => {\n    if (on) { reset(1); }\n  }}><Radio onChange={() => { if (on) { reset(1); } }} />Fixed</div>"), true},
		{"a guarded toggle beside its button", "/p/color.html", swatch, true},
		{"a button that acts only sometimes", "/p/color.html", `<div><button (click)="ready && toggle()"></button><div (click)="toggle()">#ff0000</div></div>`, false},
		{"a button that asks the same first", "/p/color.html", `<div><button (click)="ready && toggle()"></button><div (click)="ready && toggle()">#ff0000</div></div>`, true},
		{"a guarded toggle of something else", "/p/color.html", strings.Replace(swatch, "(shown = !shown)", "(wide = !wide)", 1), false},
		{"a button component named after its look", "/p/Menu.tsx", component(`<div onClick={() => setOpen(true)}><PlainButton><MenuIcon /></PlainButton></div>`), true},
		{"a button component with its own action", "/p/Menu.tsx", component(`<div onClick={() => setOpen(true)}><CopyButton><MenuIcon /></CopyButton></div>`), false},
	})
}

func TestComponentThatAnswersItsOwnClickIsRead(t *testing.T) {
	const list = `import Row from './Row';
export function List({ order }) {
  return <Row onClick={(event) => pick(event, true)}><div onClick={(event) => pick(event, false)}>{order.name}</div></Row>;
}`
	const row = `const Row = ({ children, onClick }) => (
  <section tabIndex={onClick ? 0 : -1} onClick={onClick} onKeyDown={(event) => {
    if (!onClick) { return; }
    if (event.key === 'Enter' || event.key === ' ') { onClick(event); }
  }}>{children}</section>
);
export default Row;`
	check := func(list, row string, contextual bool) {
		t.Helper()
		expectContext(t, map[string]string{"/p/List.tsx": list, "/p/Row.tsx": row}, "/p/List.tsx", "a11y-clickable-non-interactive", contextual)
	}
	check(list, row, true)
	check(list, strings.Replace(row, "tabIndex={onClick ? 0 : -1} ", "", 1), false)
	check(list, strings.Replace(row, "onClick(event); }", "onMove(event); }", 1), false)
	check(strings.Replace(list, "pick(event, false)", "drop(event, false)", 1), row, false)
	check(strings.NewReplacer("pick(event, true)", "setOpen(event, true)", "pick(event, false)", "setOpen(event, false)").Replace(list), row, false)
	check(strings.NewReplacer("(event) => pick(event, true)", "() => setOpen(true)", "(event) => pick(event, false)", "() => setOpen(false)").Replace(list), row, false)
	check(strings.NewReplacer("(event) => pick(event, true)", "() => rate(order, true)", "(event) => pick(event, false)", "() => rate(order, false)").Replace(list), row, false)
	check(list, "const Row = ({ children, onClick }) => <section onClick={onClick}>{children}</section>;\n"+strings.NewReplacer("const Row", "const Line", "default Row", "default Row").Replace(row), false)
	check(strings.Replace(list, "from './Row'", "from 'row-library'", 1), row, false)
}

func TestClickOnWrappersAndBackdropsIsContext(t *testing.T) {
	const find = `function Find() {
  const focusSearch = useCallback(() => {
    searchInput.current?.focus();
  }, []);
  return <div role="button" onClick={focusSearch}><Icon /><SearchBox ref={searchInput} /></div>;
}`
	const row = `class Row extends React.Component {
  private onBoxClick = (event: React.MouseEvent) => {
    if (!this.isLocked()) {
      event.stopPropagation();
    }
  };
  render() { return <div onClick={this.onBoxClick}><Tick on={this.props.on} onMove={this.move} /></div>; }
}`
	const box = `class Box extends React.Component {
  onKeys = event => { if (event.key === 'Escape') { this.closeBox(); } };
  closeBox = () => {
    this.props.onClose();
    this.props.player.stopSound();
  };
  render() { return <div onKeyDown={this.onKeys}><div className="modal-backdrop" style={this.props.look} onClick={this.closeBox} /><p>Hello</p></div>; }
}`
	const flip = `const Flip = () => { return <div onClick={() => setOpen(!open)}><button type="button" disabled={open}><span>More</span></button></div>; }`
	const activator = `<template><div @click="show" style="width: fit-content"><slot name="activator"></slot></div></template>`
	const overlay = `const Tour = ({ onClick, children }) => { return <div className="tour__overlay" onClick={onClick}>{children}</div>; }`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"a method that is named but not called", "/p/rate.html", `<div (click)="togglePopover"><app-stars></app-stars></div>`, true},
		{"a method that is called", "/p/rate.html", `<div (click)="togglePopover()"><app-stars></app-stars></div>`, false},
		{"a link address in a variable", "/p/Bar.tsx", component(`<span onClick={copy}>{inviteLink}</span>`), false},
		{"a link address in a Svelte variable", "/p/Bar.svelte", `<span on:click={copy}>{link}</span>`, false},
		{"a button disabled while the click still acts", "/p/Flip.tsx", flip, false},
		{"a class field that counts", "/p/Row.tsx", strings.Replace(row, "event.stopPropagation();", "event.stopPropagation(); this.clicks++;", 1), false},
		{"a card that blurs what is behind it", "/p/Tour.tsx", strings.Replace(overlay, "tour__overlay", "rounded backdrop-blur-sm", 1), false},
		{"a button placed on an overlay", "/p/Tour.tsx", strings.Replace(overlay, "tour__overlay", "overlay-button", 1), false},
		{"a class field that only stops the click", "/p/Row.tsx", row, true},
		{"a class field that also selects", "/p/Row.tsx", strings.Replace(row, "event.stopPropagation();", "event.stopPropagation(); this.pick();", 1), false},
		{"a backdrop whose class field also ends a sound", "/p/Box.tsx", box, true},
		{"a backdrop whose class field also saves", "/p/Box.tsx", strings.Replace(box, "stopSound()", "saveDraft()", 1), false},
		{"an empty layer whose class field opens", "/p/Box.tsx", strings.NewReplacer("closeBox", "focusBox", "this.props.onClose();", "if (!this.state.open) {", "this.props.player.stopSound();", "this.setState({ open: true }); }").Replace(box), false},
		{"focuses a field", "/p/Find.tsx", find, true},
		{"focuses a field and does more", "/p/Find.tsx", strings.Replace(find, "searchInput.current?.focus();", "searchInput.current?.focus(); runSearch();", 1), false},
		{"a Material form field container", "/p/field.html", `<div (click)="control.onContainerClick($event)"><ng-content></ng-content><p>Hint</p></div>`, true},
		{"an unstyled slot wrapper", "/p/Modal.vue", activator, true},
		{"a styled slot wrapper", "/p/Modal.vue", strings.Replace(activator, "width: fit-content", "cursor: pointer; border: 1px solid", 1), false},
		{"an overlay around its caller's content", "/p/Tour.tsx", overlay, true},
		{"a card around its caller's content", "/p/Tour.tsx", strings.Replace(overlay, "tour__overlay", "tour__card", 1), false},
	})
}

// Comparing every clickable element with every control took minutes on these pages.
func TestManyClickableElementsFinishQuickly(t *testing.T) {
	const elements, limit = 1000, 30 * time.Second
	for name, markup := range map[string]string{
		"rows":                    `<div onclick="showOrder(%)"><p>Order %</p><a onclick="showOrder(%)">Open</a></div>`,
		"backdrops":               `<div class="overlay" onclick="closeOrder(%)"></div><button type="button" onclick="openOrder(%)">Open</button>`,
		"one state":               `<div class="overlay" onclick="shown = false"></div><button type="button" onclick="shown = true">Open</button>`,
		"one state, full screen":  `<div class="fixed inset-0" onclick="shown = false"></div><button type="button" onclick="shown = true">Open</button>`,
		"one state, many actions": `<div class="fixed inset-0" onclick="shown = false; mark(%)"></div><button type="button" onclick="mark(%); shown = true">Open %</button>`,
		"one call":                `<div onclick="toggle()"><p>Order %</p><button type="button" disabled="{{ busy }}" onclick="toggle()">Open</button></div>`,
	} {
		t.Run(name, func(t *testing.T) {
			var page strings.Builder
			for index := range elements {
				page.WriteString(strings.ReplaceAll(markup, "%", fmt.Sprint(index)) + "\n")
			}
			for _, dialect := range []template.TemplateDialect{template.DialectHTML, template.DialectAngular} {
				if taken := fastestCheck("page.html", page.String(), dialect, limit); taken > limit {
					t.Errorf("%s took %s, limit %s", dialect, taken, limit)
				}
			}
		})
	}
}

// Every row in a block was parsed again up to the end of the file.
func TestManyRowsInOneBlockFinishQuickly(t *testing.T) {
	const rows, limit = 2000, 30 * time.Second
	for _, example := range []struct {
		name, file, opens, row, closes string
		dialect                        template.TemplateDialect
	}{
		{"Angular radio buttons", "page.html", "@if (ready) {", `<div (click)="pick(%)"><input type="radio" [checked]="on" />Kind %</div>`, "}", template.DialectAngular},
		{"Angular links", "page.html", "@if (ready) {", `<div (click)="router.navigate(['/orders', order%])"><a [routerLink]="['/orders', order%]">Order</a></div>`, "}", template.DialectAngular},
		{"Svelte radio buttons", "page.svelte", "{#each kinds as kind}", `<div on:click={() => pick(%)}><input type="radio" checked={on} />Kind %</div>`, "{/each}", template.DialectSvelte},
		{"Svelte links", "page.svelte", "{#each orders as order}", "<div on:click={() => goto(`/orders/${order%}`)}><a href={`/orders/${order%}`}>Order</a></div>", "{/each}", template.DialectSvelte},
	} {
		t.Run(example.name, func(t *testing.T) {
			var page strings.Builder
			page.WriteString(example.opens + "\n")
			for index := range rows {
				page.WriteString(strings.ReplaceAll(example.row, "%", fmt.Sprint(index)) + "\n")
			}
			page.WriteString(example.closes)
			if taken := fastestCheck(example.file, page.String(), example.dialect, limit); taken > limit {
				t.Errorf("took %s, limit %s", taken, limit)
			}
		})
	}
}

// fastestCheck tries again when a check takes too long, because the machine may be busy with something else.
func fastestCheck(file, page string, dialect template.TemplateDialect, limit time.Duration) time.Duration {
	const attempts = 3
	fastest := time.Hour
	for attempt := 0; attempt < attempts && fastest > limit; attempt++ {
		start := time.Now()
		corerules.CheckMarkupInFileSystem(nil, template.TemplateDocument(file, page, dialect, nil))
		fastest = min(fastest, time.Since(start))
	}
	return fastest
}
