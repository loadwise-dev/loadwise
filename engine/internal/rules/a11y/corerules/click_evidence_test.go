package corerules_test

import (
	"strings"
	"testing"
)

type contextExample struct {
	name, page, source string
	contextual         bool
}

func expectExamples(t *testing.T, ruleID string, examples []contextExample) {
	t.Helper()
	for _, example := range examples {
		t.Run(example.name, func(t *testing.T) {
			expectContext(t, map[string]string{example.page: example.source}, example.page, ruleID, example.contextual)
		})
	}
}

func TestBackdropThatOnlyDismissesIsContext(t *testing.T) {
	const tray = `export function Tray({ shown, setShown }) {
  return <section>{shown && <div className="tray-backdrop" onClick={() => setShown(false)} />}
    <button type="button" onClick={() => { refocus(); setShown(false); }}>Done</button></section>;
}`
	const panel = `<template><div class="veil" @click.self="visible = false"><p>Hello</p><button type="button" @click="refocus(); visible = false">Got it</button></div></template>`
	const scrim = `export const Scrim = ({ onDismiss }) => <div className="scrim" onClick={onDismiss} />;`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"a button closes the same state", "/p/Tray.tsx", tray, true},
		{"nothing else closes it", "/p/Tray.tsx", strings.Replace(tray, `<button type="button" onClick={() => { refocus(); setShown(false); }}>Done</button>`, "<p>Done</p>", 1), true},
		{"the button closes another state", "/p/Tray.tsx", strings.Replace(tray, `refocus(); setShown(false)`, `refocus(); setOther(false)`, 1), true},
		{"the button is out of the Tab order", "/p/Tray.tsx", strings.Replace(tray, `<button type="button"`, `<button type="button" tabIndex={-1}`, 1), true},
		{"the layer opens something", "/p/Tray.tsx", strings.Replace(tray, "setShown(false)} />", "setShown(true)} />", 1), false},
		{"an element that is no layer", "/p/Tray.tsx", strings.Replace(tray, "tray-backdrop", "tray-row", 1), false},
		{"a small close icon", "/p/Tray.tsx", strings.Replace(tray, "tray-backdrop", "overlay-close", 1), false},
		{"a wrapping layer that answers only for itself", "/p/Hint.vue", panel, true},
		{"a wrapping layer that answers for its content", "/p/Hint.vue", strings.Replace(panel, "@click.self", "@click", 1), false},
		{"an empty backdrop alone in its file", "/p/Scrim.tsx", scrim, true},
		{"an empty backdrop with a closing prop", "/p/Shade.tsx", `export const Shade = ({ shown, hide }) => shown ? <div className="shade-overlay" onClick={hide} /> : null;`, true},
		{"an empty backdrop with a function from elsewhere", "/p/Shade.tsx", `import { hide } from "./state"; export const Shade = ({ shown }) => shown ? <div className="shade-overlay" onClick={hide} /> : null;`, true},
		{"a layer with text", "/p/Scrim.tsx", strings.Replace(scrim, "/>", ">Close me</div>", 1), false},
	})
}

func TestClickThatRepeatsAnotherControlIsContext(t *testing.T) {
	const row = `export function Row({ item }) {
  const linkRef = useRef(null);
  return <li onClick={() => linkRef.current?.click()}><a href={item.url} ref={linkRef}>{item.title}</a><p>{item.text}</p></li>;
}`
	const box = `export function Tags() {
  const inputRef = useRef(null);
  return <div className="box" onClick={() => inputRef.current?.focus()}><TagInput ref={inputRef} /></div>;
}`
	const canvas = `export function Board({ clear }) {
  const onBlank = (event) => { if (event.target !== event.currentTarget) return; clear(); };
  return <div onClick={onBlank}><Card /></div>;
}`
	const rendered = `export const Choice = ({ pick }) => <Command.Item focusable render={<div onClick={pick}>One</div>} />;`
	const menu = `<template><ul @click="closeMenu"><li><button type="button" @click.stop="move(1)">Up</button></li></ul></template>`
	const entry = `export const Entry = ({ ready, open }) => {
  const enter = () => { if (ready) open(); };
  return <div onClick={enter}><p>Entry</p><button type="button" disabled={!ready} onClick={(event) => { event.stopPropagation(); enter(); }}>Open</button></div>;
}`
	const picked = `export const Pick = ({ choose }) => {
  const onOwn = useCallback((event) => { if (event.currentTarget === event.target) { choose(event); } }, [choose]);
  return <li onClick={onOwn}><label>One <input type="checkbox" onChange={choose} /></label></li>;
}`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"closes the menu of its buttons", "/p/Menu.vue", menu, true},
		{"opens something around its buttons", "/p/Menu.vue", strings.Replace(menu, "closeMenu", "openMenu", 1), false},
		{"closes from a text of its own", "/p/Menu.vue", strings.Replace(menu, "<li><button", "<li>Close</li><li><button", 1), false},
		{"both depend on one flag", "/p/Entry.tsx", entry, true},
		{"the button depends on another flag", "/p/Entry.tsx", strings.Replace(entry, "disabled={!ready}", "disabled={!allowed}", 1), false},
		{"one branch for its own area", "/p/Pick.tsx", picked, true},
		{"another branch for its content", "/p/Pick.tsx", strings.Replace(picked, "choose(event); }", "choose(event); } else { expand(); }", 1), false},
		{"clicks its own link", "/p/Row.tsx", row, true},
		{"also does something else", "/p/Row.tsx", strings.Replace(row, "() => linkRef.current?.click()", "() => { track(item); linkRef.current?.click(); }", 1), false},
		{"clicks an element nobody can Tab to", "/p/Row.tsx", strings.Replace(row, "ref={linkRef}>{item.title}", "ref={linkRef} tabIndex={-1}>{item.title}", 1), false},
		{"clicks something the file does not show", "/p/Row.tsx", strings.Replace(row, "ref={linkRef}", "", 1), false},
		{"focuses the field inside", "/p/Tags.tsx", box, true},
		{"focuses and saves", "/p/Tags.tsx", strings.Replace(box, "() => inputRef.current?.focus()", "() => { save(); inputRef.current?.focus(); }", 1), false},
		{"only its own blank area", "/p/Board.tsx", canvas, true},
		{"every click inside counts", "/p/Board.tsx", strings.Replace(canvas, "if (event.target !== event.currentTarget) return; ", "", 1), false},
		{"handed over as the element to render", "/p/Choice.tsx", rendered, true},
		{"handed over as a child", "/p/Choice.tsx", strings.Replace(rendered, "render={<div onClick={pick}>One</div>} />", "><div onClick={pick}>One</div></Command.Item>", 1), false},
	})
}

func TestButtonTypeDecidedByTheScriptIsContext(t *testing.T) {
	const cancels = `export function Login() {
  const togglePassword = (event) => { event.preventDefault(); reveal(); };
  return <form onSubmit={login}><input name="user" /><button onClick={togglePassword}>Show</button></form>;
}`
	const owner = `export const Terms = (props) => <form onSubmit={props.save}><button onClick={(event) => props.onToggle(event)}>More</button></form>;`
	expectExamples(t, "a11y-button-missing-type", []contextExample{
		{"cancels first", "/p/Login.tsx", cancels, true},
		{"cancels on one path", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "if (locked) event.preventDefault();", 1), false},
		{"cancels on one path over two lines", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    if (locked)\n      event.preventDefault();\n   ", 1), false},
		{"cancels after else on its own line", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    if (open) close(); else\n      event.preventDefault();\n   ", 1), false},
		{"cancels after an operator", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    locked &&\n      event.preventDefault();\n   ", 1), false},
		{"cancels after a condition and a comment", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    if (isLocked(name)) // keep\n      event.preventDefault();\n   ", 1), false},
		{"cancels after a call without a semicolon", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    track()\n    event.preventDefault()\n   ", 1), true},
		{"cancels after a comment", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    // Stop the form (see below):\n    event.preventDefault()\n   ", 1), true},
		{"cancels after an address in a string", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    visit('https://example.com')\n    event.preventDefault()\n   ", 1), true},
		{"cancels after a braced condition", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    if (locked) { warn() }\n    event.preventDefault()\n   ", 1), true},
		{"cancels after a counter", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "\n    clicks++\n    event.preventDefault()\n   ", 1), true},
		{"may leave before cancelling", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault();", "if (locked) return; event.preventDefault();", 1), false},
		{"cancels inline after other work", "/p/Login.tsx", strings.Replace(cancels, "{togglePassword}", "{(event) => { const id = read(); event.preventDefault(); reveal(id); }}", 1), false},
		{"saves in a form without a submit handler", "/p/Contact.tsx", `export const Contact = ({ save }) => <form><button onClick={save}>Save</button></form>;`, false},
		{"cancels another event", "/p/Login.tsx", strings.Replace(cancels, "event.preventDefault()", "other.preventDefault()", 1), false},
		{"passes the event to the owner", "/p/Terms.tsx", owner, true},
		{"passes nothing to the owner", "/p/Terms.tsx", strings.Replace(owner, "(event) => props.onToggle(event)", "() => props.onToggle()", 1), false},
	})
}

func TestFocusGuardsAndScriptedDialogsAreContext(t *testing.T) {
	const guard = `export const Trap = ({ back }) => <div aria-hidden="true" tabIndex={0} onFocus={back}></div>;`
	const dialog = `export const Ask = () => <div className="modal fade" id="ask" aria-hidden="true" data-bs-backdrop="static">
  <div className="modal-dialog"><div className="modal-content"><button type="button" onClick={answer}>Yes</button></div></div></div>;`
	expectExamples(t, "a11y-aria-hidden-focus", []contextExample{
		{"empty focus guard", "/p/Trap.tsx", guard, true},
		{"no focus handler", "/p/Trap.tsx", strings.Replace(guard, " onFocus={back}", "", 1), false},
		{"a guard that can be clicked", "/p/Trap.tsx", strings.Replace(guard, "onFocus={back}", "onFocus={back} onClick={back}", 1), false},
		{"closed Bootstrap dialog", "/p/Ask.tsx", dialog, true},
		{"no Bootstrap options", "/p/Ask.tsx", strings.Replace(dialog, ` data-bs-backdrop="static"`, "", 1), true},
		{"not Bootstrap's nesting", "/p/Ask.tsx", strings.Replace(dialog, "modal-content", "inner", 1), true},
	})
}

func TestCopiedPdfViewerTabOrderIsContext(t *testing.T) {
	const viewer = `<!DOCTYPE html><html lang="en"><head><title>PDF</title></head><body><div id="outerContainer"><div id="sidebarContainer"></div><div id="mainContainer"><div id="toolbarContainer"></div><div id="secondaryToolbar"></div><div id="findbar"></div><button id="find" title="Find" tabindex="12">Find</button><div id="viewerContainer"></div></div></div></body></html>`
	expectExamples(t, "a11y-positive-tabindex", []contextExample{
		{"viewer page", "/p/viewer.html", viewer, true},
		{"a page with one of the ids", "/p/viewer.html", strings.Replace(viewer, "outerContainer", "page", 1), false},
		{"a page with the main ids but not the toolbars", "/p/viewer.html", strings.Replace(viewer, `<div id="toolbarContainer"></div><div id="secondaryToolbar"></div><div id="findbar"></div>`, "", 1), false},
	})
}

func TestAnchorThatIsACompleteButtonIsContext(t *testing.T) {
	const anchor = `export const More = () => <a role="button" tabIndex={0} onClick={open} onKeyDown={(event) => { if (event.key === "Enter" || event.key === " ") open(); }}>More</a>;`
	expectExamples(t, "a11y-placeholder-link-action", []contextExample{
		{"role, Tab stop and keys", "/p/More.tsx", anchor, true},
		{"Enter alone", "/p/More.tsx", strings.Replace(anchor, ` || event.key === " "`, "", 1), false},
	})
}

func TestButtonFilledByItsReceiverIsContext(t *testing.T) {
	const words = `export const Note = () => <p>{createInterpolateElement(text, { help: <button type="button" onClick={open} /> })}</p>;`
	const localized = `<!DOCTYPE html><html lang="en"><head><title>A</title></head><body><button type="button" data-app-l10n-title="closeLabel"></button></body></html>`
	expectExamples(t, "a11y-button-missing-name", []contextExample{
		{"words come from a translation", "/p/Note.tsx", words, true},
		{"rendered as it stands", "/p/Note.tsx", `export const Note = () => <p><button type="button" onClick={open} /></p>;`, false},
		{"localized title", "/p/page.html", localized, true},
		{"another data attribute", "/p/page.html", strings.Replace(localized, "data-app-l10n-title", "data-app-tracking", 1), false},
	})
}

func TestClickTheKeyboardAlreadyRunsIsContext(t *testing.T) {
	const list = `export function Finder({ items, pick }) {
  const [current, setCurrent] = useState(0);
  const onKey = (event) => {
    if (event.key === "ArrowDown") setCurrent(current + 1);
    else if (event.key === "Enter") pick(items[current]);
  };
  return <section><input aria-label="Find" onKeyDown={onKey} />{items.map((item) => <p onClick={() => pick(item)}>{item.name}</p>)}</section>;
}`
	const owned = `export const Fold = ({ flip, keys }) => <div tabIndex="0" onKeyDown={keys}><p onClick={flip}>More</p></div>;`
	const trigger = `export const Next = ({ search }) => <div onClick={() => search("x")}><Tooltip><TooltipTrigger><ArrowIcon /></TooltipTrigger></Tooltip></div>;`
	const sheet = `export const Side = ({ flip, wide }) => <div className={styles.side} onClick={flip}><div onClick={(event) => event.stopPropagation()}>{wide && <FlatButton onClick={flip}>Close</FlatButton>}</div></div>;`
	const drop = `export const Drop = ({ disabled, browse }) => <div onClick={disabled ? undefined : browse}><p>Drop a file or <button type="button" disabled={disabled} onClick={(event) => { event.stopPropagation(); browse(); }}>browse</button></p></div>;`
	const canvas = `<div class="cells" (click)="unselectCell()"><app-grid [cells]="cells"></app-grid></div>`
	const card = "export const Cards = ({ boxes, old }) => <section><p>Boxes</p>{boxes.map((box) => <li><Link href={`/box/${box.id}`}>{box.name}</Link><div onClick={() => router.push(`/box/${box.id}`)}>{box.age}</div></li>)}</section>;"
	const prompt = `export function Prompt({ locked, textareaRef }) {
  const onSurface = useCallback(
    (e: React.MouseEvent<HTMLDivElement>) => {
      if (locked) return
      if (e.target === textareaRef.current) return
      if ((e.target as HTMLElement).closest('button')) return
      textareaRef.current?.focus()
    },
    [locked, textareaRef]
  )
  return <div className="text" onClick={onSurface}><div>{!locked && <i>x</i>}<GrowingTextarea inputRef={textareaRef} /></div></div>;
}`
	const guarded = `export const Log = ({ rows, open }) => rows.map((row) => <tr onClick={(event) => {
    if ((event.target as HTMLElement).closest("button, a")) return
    open(row)
  }}><td><button type="button" onClick={() => open(row)}>{row.name}</button></td></tr>);`
	const flips = `export const Only = ({ only, setOnly }) => <div onClick={() => setOnly(!only)}><Checkbox checked={only} onChange={setOnly} /><i className="star" /></div>;`
	const links = `export const Nav = ({ closeDrawer }) => <div onClick={closeDrawer}><NavRow to="/" /><Divider /><NavRow to="/two" /></div>;`
	const hint = `export const Hint = ({ children }) => <span onMouseEnter={show} onFocus={show} onBlur={hide} onClick={hide}>{children}</span>;`
	expectExamples(t, "a11y-clickable-non-interactive", []contextExample{
		{"arrow keys and Enter pick an option nothing announces", "/p/Finder.tsx", list, false},
		{"the Tab stop around it handles keys", "/p/Fold.tsx", owned, true},
		{"the element around it is no Tab stop", "/p/Fold.tsx", strings.Replace(owned, ` tabIndex="0"`, "", 1), false},
		{"another click in the same Tab stop", "/p/Fold.tsx", strings.Replace(owned, "</p></div>", `</p><img alt="Close" src="a.png" onClick={close} role="presentation" /></div>`, 1), false},
		{"a trigger that renders a button", "/p/Next.tsx", trigger, true},
		{"a trigger that renders nothing", "/p/Next.tsx", `import { TooltipTrigger } from "react-aria-components";` + "\n" + trigger, false},
		{"a trigger that uses its child", "/p/Next.tsx", strings.Replace(trigger, "<TooltipTrigger>", "<TooltipTrigger asChild>", 1), false},
		{"a button in the panel repeats it", "/p/Side.tsx", sheet, true},
		{"the panel's button does something else", "/p/Side.tsx", strings.Replace(sheet, "<FlatButton onClick={flip}", "<FlatButton onClick={save}", 1), false},
		{"both do nothing while disabled", "/p/Drop.tsx", drop, true},
		{"only the button can be disabled", "/p/Drop.tsx", strings.Replace(drop, "{disabled ? undefined : browse}", "{browse}", 1), false},
		{"drops the selection", "/p/cells.component.html", canvas, true},
		{"makes a selection", "/p/cells.component.html", strings.Replace(canvas, "unselectCell", "selectCell", 1), false},
		{"closes its own hint", "/p/Hint.tsx", hint, true},
		{"the hint does not show on focus", "/p/Hint.tsx", strings.Replace(hint, " onFocus={show}", "", 1), true},
		{"stops the click in one variant", "/p/Tip.tsx", `export const Tip = ({ card }) => <span onClick={card ? undefined : (event) => event.stopPropagation()}>Tip</span>;`, true},
		{"stops the click or saves", "/p/Tip.tsx", `export const Tip = ({ card, save }) => <span onClick={card ? save : (event) => event.stopPropagation()}>Tip</span>;`, false},
		{"stops the click while renaming", "/p/Tip.tsx", `export const Tip = ({ naming, flip }) => <span onClick={naming ? (event) => event.stopPropagation() : flip}>Tip</span>;`, false},
		{"stops the click and picks", "/p/Tip.tsx", `export const Tip = ({ pick }) => <span onClick={(event) => { event.stopPropagation(); pick!(1); }}>Tip</span>;`, false},
		{"stops a typed click in one variant", "/p/Tip.tsx", `export const Tip = ({ card }) => <span onClick={card ? undefined : (event: React.MouseEvent) => event.stopPropagation()}>Tip</span>;`, true},
		{"stops the click through another object", "/p/Tip.tsx", `export const Tip = ({ player }) => <span onClick={() => player.stopPropagation()}>Tip</span>;`, false},
		{"stops the click and saves", "/p/Tip.tsx", `export const Tip = ({ save }) => <span onClick={(event) => { if (event.altKey) event.stopPropagation(); save(); }}>Tip</span>;`, false},
		{"a lint comment over several lines", "/p/Pop.tsx", "export const Pop = ({ close }) => <section>\n{/* eslint-disable-next-line jsx-a11y/alt-text,\n jsx-a11y/click-events-have-key-events */}\n<p onClick={close}>x</p></section>;", true},
		{"a lint comment for another rule", "/p/Pop.tsx", "export const Pop = ({ close }) => <section>\n{/* eslint-disable-next-line jsx-a11y/alt-text,\n jsx-a11y/no-autofocus */}\n<p role=\"button\" onClick={close}>x</p></section>;", false},
		{"focus runs the same", "/p/topic.component.html", `<div tabindex="0" (click)="toggle(1)" (focus)="toggle(1)">Topic</div>`, true},
		{"focus runs something else", "/p/topic.component.html", `<div tabindex="0" (click)="toggle(1)" (focus)="mark(1)">Topic</div>`, false},
		{"closes around passed content", "/p/Sheet.tsx", `export const Sheet = ({ onClose, children }) => <div className="sheet" onClick={onClose}>{children}</div>;`, true},
		{"opens around passed content", "/p/Sheet.tsx", `export const Sheet = ({ onOpen, children }) => <div className="sheet" onClick={onOpen}>{children}</div>;`, false},
		{"a lint comment in the tag", "/p/Head.tsx", "export const Head = ({ pick }) => <div // eslint-disable-line jsx-a11y/click-events-have-key-events\n  onClick={pick}>Head</div>;", true},
		{"a note about the keyboard", "/p/Card.svelte", "<!-- Pointer convenience: the title button is the semantic control. -->\n<div on:click={open}><p>Card</p></div>", true},
		{"a note about a problem", "/p/Card.svelte", "<!-- TODO: add keyboard support -->\n<div on:click={open}><p>Card</p></div>", false},
		{"empties the selection", "/p/Stage.tsx", "export const Stage = () => {\n  const leave = () => {\n    selectNode(undefined);\n    editingNode.set(null);\n  };\n  return <div onClick={leave}><Canvas /></div>;\n};", true},
		{"saves before it empties the selection", "/p/Stage.tsx", "export const Stage = () => {\n  const leave = () => save().then(() => {\n    selectNode(undefined);\n  });\n  return <div onClick={leave}><Canvas /></div>;\n};", false},
		{"empties the selection and saves", "/p/Stage.tsx", "export const Stage = () => {\n  const leave = () => {\n    selectNode(undefined);\n    save();\n  };\n  return <div onClick={leave}><Canvas /></div>;\n};", false},
		{"a guarded row around the same button", "/p/Log.tsx", guarded, true},
		{"a guarded row around another button", "/p/Log.tsx", strings.Replace(guarded, "onClick={() => open(row)}", "onClick={() => copy(row)}", 1), false},
		{"focuses itself", "/p/dates.html", `<span tabindex="0" title="Saved on Monday" @click="$el.focus()">Monday</span>`, true},
		{"focuses itself outside the Tab order", "/p/dates.html", `<span title="Saved on Monday" @click="$el.focus()">Monday</span>`, false},
		{"flips the checkbox inside", "/p/Only.tsx", flips, true},
		{"the checkbox inside does something else", "/p/Only.tsx", strings.Replace(flips, "onChange={setOnly}", "onChange={save}", 1), false},
		{"the checkbox inside is out of the Tab order", "/p/Only.tsx", strings.Replace(flips, "<Checkbox", "<Checkbox tabIndex={-1}", 1), false},
		{"closes the drawer around links", "/p/Nav.tsx", links, true},
		{"opens the drawer around links", "/p/Nav.tsx", strings.ReplaceAll(links, "closeDrawer", "openDrawer"), false},
		{"closes the drawer around something else", "/p/Nav.tsx", strings.Replace(links, `<NavRow to="/two" />`, "<NavRow />", 1), false},
		{"closes the drawer around a guarded list of links", "/p/Nav.tsx", strings.Replace(links, `<NavRow to="/two" />`, `<Can yes={() => <><Divider /><NavRow to="/two" /></>} />`, 1), true},
		{"reveals a sentence with a link", "/p/Note.vue", `<template><div @click="muted = false"><Phrase><template #name><UserLink :to="page">Someone</UserLink></template></Phrase></div></template>`, false},
		{"a link beside it leads there", "/p/Cards.tsx", card, true},
		{"the link beside it leads elsewhere", "/p/Cards.tsx", strings.Replace(card, "href={`/box/${box.id}`}", "href={`/box/${box.id}/edit`}", 1), false},
		{"the link is in another list", "/p/Cards.tsx", strings.Replace(strings.Replace(card, "<p>Boxes</p>", "<p>{old.map((box) => <Link href={`/box/${box.id}`}>{box.name}</Link>)}</p>", 1), "<li><Link href={`/box/${box.id}`}>{box.name}</Link>", "<li>", 1), false},
		{"focus runs the same while enabled", "/p/Values.vue", `<template><div :tabindex="off ? -1 : 0" @focus="!off && edit(row)" @click="!off && edit(row)">{{ row }}</div></template>`, true},
		{"focuses the field unless it is locked", "/p/Prompt.tsx", prompt, true},
		{"a named stop", "/p/Box.tsx", `export const Box = () => <div onClick={(event) => stopProp(event)}><p>Text</p></div>;`, true},
	})
}
