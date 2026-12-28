package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestBlankAreaHandlerMayCarryAComment(t *testing.T) {
	variants(t, `function Menu() {
  const handleClick = (event) => {
    // only a click beside the list
    if (event.target === event.currentTarget) {
      toggleMenu();
    }
  };
  return <div onClick={handleClick}><nav>menu</nav></div>
}`, map[string]string{
		"=== event.currentTarget": "=== other",
	}, jsxPage)
}

func TestSwitchRepeatsARowThatCallsADeclaredFunction(t *testing.T) {
	variants(t, `function Row() {
  const changeBounce = async (checked) => {
    await save({ bounce: checked });
  };
  return <div onClick={() => changeBounce(!config.bounce)}><h3>Bounce</h3><div onClick={(e) => e.stopPropagation()}><Switch checked={config.bounce} onCheckedChange={changeBounce} /></div></div>
}`, map[string]string{
		"checked={config.bounce}":        "checked={config.other}",
		"onCheckedChange={changeBounce}": "onCheckedChange={save}",
	}, jsxPage)
}

func TestHandlerActsOnlyOnTheNativeControlInside(t *testing.T) {
	variants(t, `function TaskBox({ done }) { return <input type="checkbox" checked={done} readOnly /> }
function Item({ line }) {
  return <li onClick={(e) => {
    // nested items bubble too
    const target = e.target as HTMLElement;
    if (target.tagName === "INPUT" && target.closest("li") === e.currentTarget) onToggle(line);
  }}><b>x</b>{children}</li>
}`, map[string]string{
		`=== "INPUT"`:             `!== "INPUT"`,
		`"INPUT"`:                 `"SPAN"`,
		"onToggle(line);":         "onToggle(line);\n    select(line);",
		" && target":              " || target",
		`type="checkbox"`:         `type="text"`,
		"e.target as HTMLElement": "e.currentTarget as HTMLElement",
	}, jsxPage)
}

func TestHandlerOnlyClicksAButtonItFindsInside(t *testing.T) {
	variants(t, `function Row({ children }) {
  return <div onClick={(event) => {
    if (!systemMenu()) return;
    const pill = event.currentTarget.querySelector<HTMLButtonElement>("[data-pill]");
    if (pill && !pill.contains(event.target as Node)) pill.click();
  }}><b>x</b>{children}</div>
}`, map[string]string{
		"<HTMLButtonElement>":               "<HTMLDivElement>",
		"pill.click();":                     "open();",
		"event.currentTarget.querySelector": "document.querySelector",
	}, jsxPage)
}

func TestAssignedLocationRepeatsTheLinkInside(t *testing.T) {
	variants(t, `<div><div onclick="window.location = '/';"><h1><a href="/">Home</a></h1></div></div>`, map[string]string{
		`href="/"`:     `href="/about"`,
		`'/';`:         `'/'; track();`,
		`<a href="/">`: `<a href="/" tabindex="-1">`,
	}, htmlPage)
}

func TestConditionalLinkDoesNotRepeatTheClick(t *testing.T) {
	variants(t, `function Card({ url }) {
  return <div onClick={() => navigate(url)}><Link to={url}>open</Link></div>
}`, map[string]string{
		"<Link to={url}>open</Link>": "{ready && <Link to={url}>open</Link>}",
		"<Link ":                     "<Link tabIndex={-1} ",
	}, jsxPage)
	assertClickContext(t, jsxPage(`function Card({ url, title }) {
  return <div onClick={() => navigate(url)}>{title ? <Link to={url}>{title}</Link> : <Link to={url}>untitled</Link>}</div>
}`), true)
}

func TestControlInAnotherSolidBranchIsNotNearby(t *testing.T) {
	const source = `import { Match, Switch } from "solid-js";
function Note() {
  return <Switch><Match when={a()}><button onClick={() => openThread(props.note)}>open</button><div onClick={() => openThread(props.note)}>text</div></Match></Switch>
}`
	variants(t, source, map[string]string{
		`<button onClick={() => openThread(props.note)}>open</button>`: ``,
		"<div onClick": "</Match><Match when={b()}><div onClick",
	}, jsxPage)
}

func TestEnterWithMoreArgumentsIsAnotherChoice(t *testing.T) {
	variants(t, `function List({ results }) {
  const onKeyDown = (event) => {
    if (event.key === 'ArrowDown') setActive(active + 1);
    if (event.key === 'Enter') open(results[active].id);
  };
  return <div onKeyDown={onKeyDown}><input />{results.map((item, index) => <div className={index === active ? 'on' : ''} onClick={() => open(item.id)}>{item.name}</div>)}</div>
}`, map[string]string{
		"open(results[active].id)": "open(results[active].id, { newTab: true })",
	}, jsxPage)
}

func TestLayerOverTheScreenIsNotClosedByItsButtons(t *testing.T) {
	variants(t, `function Menu() {
  return <div className="relative" onClick={() => setOpen(false)}><button onClick={save}>Save</button><a href="/x">x</a></div>
}`, map[string]string{
		`className="relative"`: `className="fixed inset-0"`,
	}, jsxPage)
	// Escape gives the keyboard the way to close that the blank area gives the pointer.
	assertClickContext(t, jsxPage(`function Menu() {
  const onKeyDown = (event) => { if (event.key === 'Escape') setOpen(false); };
  return <div className="fixed inset-0" onClick={() => setOpen(false)}><button onClick={save}>Save</button><a href="/x">x</a></div>
}`), true)
}

func TestCheckboxBoundToTheSameListRepeatsTheCardClick(t *testing.T) {
	variants(t, `<div @click.prevent="toggleSelect(file.name)"><div class="teaser"></div><div><input type="checkbox" :value="file.name" v-model="selected" @click.stop> {{ file.name }}</div></div>`, map[string]string{
		`:value="file.name"`: `:value="file.id"`,
		`type="checkbox"`:    `type="text"`,
		`toggleSelect(`:      `preview(`,
		`@click.stop>`:       `@click.stop disabled>`,
		`<input `:            `<input tabindex="-1" `,
	}, vuePage)
	// A Vue template kept in an HTML file binds the same way.
	assertClickContext(t, htmlPage(`<div @click="toggleSelect(file.name)"><input type="checkbox" :value="file.name" v-model="selected" @click.stop></div>`), true)
}

// Enter does not click a link without an address or a text field, and what has the focus is not what was clicked.
func TestNativeControlMustAnswerTheKeyboard(t *testing.T) {
	variants(t, `function Pages() {
  return <div onClick={(e) => { if (e.target.tagName === "A") goTo(e.target.dataset.page); }}><a href="?p=1" data-page="1">1</a><a href="?p=2" data-page="2">2</a></div>
}`, map[string]string{
		`<a href="?p=2"`:   `<a`,
		`<a href="?p=1"`:   `<a href="?p=1" tabIndex={-1}`,
		`e.target.tagName`: `document.activeElement.tagName`,
	}, jsxPage)
	// The links of a rendered text are not in the source; reading their address shows that they have one.
	variants(t, `function Article({ html }) {
  return <div onClick={(e) => { if (e.target.tagName === "A") openOutside(e.target.href); }}><b>x</b>{html}</div>
}`, map[string]string{
		`e.target.href`: `e.target.dataset.page`,
	}, jsxPage)
}

func TestFoundButtonInTheMarkupMustBeInReach(t *testing.T) {
	variants(t, `function Row() {
  return <div onClick={(event) => {
    const pill = event.currentTarget.querySelector<HTMLButtonElement>("[data-pill]");
    pill?.click();
  }}><b>x</b><button className="hidden md:flex" data-pill onClick={choose}>choose</button></div>
}`, map[string]string{
		"hidden md:flex": "hidden",
		"data-pill on":   "tabIndex={-1} data-pill on",
	}, jsxPage)
}

func TestFoundButtonMustNotStandInAHiddenPart(t *testing.T) {
	variants(t, `function Row() {
  return <div onClick={(event) => {
    const pill = event.currentTarget.querySelector<HTMLButtonElement>("[data-pill]");
    pill?.click();
  }}><b>x</b><fieldset className="wide"><p><button data-pill onClick={choose}>choose</button></p></fieldset></div>
}`, map[string]string{
		`className="wide"`: `className="hidden"`,
		"<fieldset ":       "<fieldset disabled ",
	}, jsxPage)
}

func TestNativeControlMustNotBeHidden(t *testing.T) {
	variants(t, `function Option() {
  return <div onClick={(e) => { if (e.target.tagName === "INPUT") choose(); }}><label><span className="wide"><input type="checkbox" /></span>all</label></div>
}`, map[string]string{
		`className="wide"`: `className="hidden"`,
		`<input `:          `<input style="display: none" `,
	}, jsxPage)
}

func TestHiddenButtonDoesNotBringTheKeyboardToTheWrapper(t *testing.T) {
	variants(t, `function Row() { return <div onClick={choose}><b>x</b><button className="wide">choose</button></div> }`, map[string]string{
		`"wide"`: `"hidden"`,
	}, jsxPage)
}

func TestLinkMustBeShownInEveryCase(t *testing.T) {
	variants(t, `function Card({ url }) {
  return <div onClick={() => navigate(url)}><div className="hidden md:block"><Link to={url}>open</Link></div>text</div>
}`, map[string]string{
		"hidden md:block": "hidden group-hover:block",
	}, jsxPage)
	assertClickContext(t, jsxPage(`function Card({ url }) {
  return <div onClick={() => navigate(url)}><Link to={url} style={{ color: 'inherit' }}>open</Link>text</div>
}`), true)
	variants(t, `<div onclick="location = '/cart'"><a style="color: red" href="/cart">Cart</a></div>`, map[string]string{
		"color: red": "display: none",
	}, htmlPage)
	assertClickContext(t, jsxPage(`function Card({ url }) {
  return <div onClick={() => navigate(url)}>{isNew && <Link to={url}>new</Link>}{isHot && <Link to={url}>hot</Link>}</div>
}`), false)
	variants(t, `<div @click="router.push(url)"><RouterLink v-if="title" :to="url">{{ title }}</RouterLink><RouterLink v-else :to="url">untitled</RouterLink></div>`, map[string]string{
		"v-else": `v-else-if="name"`,
	}, vuePage)
}

func TestLinkInAConditionalPartDoesNotRepeatTheClick(t *testing.T) {
	variants(t, `function Card({ url }) {
  return <div onClick={() => navigate(url)}><section><p><Link to={url}>open</Link></p></section>text</div>
}`, map[string]string{
		"<section><p><Link to={url}>open</Link></p></section>": "{isOpen && <section><p><Link to={url}>open</Link></p></section>}",
	}, jsxPage)
	variants(t, `<div @click="router.push(url)"><div class="wide"><RouterLink :to="url">open</RouterLink></div>text</div>`, map[string]string{
		`class="wide"`: `v-if="isOpen"`,
	}, vuePage)
}

func TestLinksMustStandInTheBranchesOfOneChoice(t *testing.T) {
	variants(t, `function Card({ url }) {
  return <div onClick={() => navigate(url)}>{title ? <p><Link to={url}>{title}</Link></p> : <Link to={url}>untitled</Link>}</div>
}`, map[string]string{
		"</p> : <Link": "</p> : <i>none</i>}{isNew ? <i>new</i> : <Link",
		"</p> : ":      "</p> : isNew ? <i>new</i> : ",
	}, jsxPage)
	variants(t, `<div @click="router.push(url)"><RouterLink v-if="title" :to="url">{{ title }}</RouterLink><RouterLink v-else :to="url">untitled</RouterLink></div>`, map[string]string{
		"<RouterLink v-else": `<i v-else>none</i><i v-if="isNew">new</i><RouterLink v-else`,
	}, vuePage)
	svelte := func(source string) *template.MarkupDocument {
		return template.TemplateDocument("Card.svelte", source, template.DialectSvelte, nil)
	}
	variants(t, `<div on:click={() => goto(url)}>{#if title}<a href={url}>{title}</a>{:else}<a href={url}>untitled</a>{/if}</div>`, map[string]string{
		"{:else}":  "{:else}none{/if}{#if isNew}new{:else}",
		"{:else}<": "{:else if name}<",
	}, svelte)
}

func TestOneOpenedItemIsNotTheCheckedList(t *testing.T) {
	variants(t, `<li @click="toggleSelect(item.id)"><input type="checkbox" :value="item.id" v-model="selectedIds" @click.stop>{{ item.name }}</li>`, map[string]string{
		"toggleSelect(": "selectItem(",
		"selectedIds":   "checkedIds",
	}, vuePage)
}

func htmlPage(source string) *template.MarkupDocument {
	return template.TemplateDocument("page.html", source, template.DialectHTML, nil)
}
