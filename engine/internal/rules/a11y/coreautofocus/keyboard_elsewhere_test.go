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

func readScript(file, source string) *template.MarkupDocument {
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/" + file, Path: "/r/s.tsx"}, source, core.ScriptKindTSX)
	return a11ycore.JSXDocument(parsed, file)
}

func assertScriptChanges(t *testing.T, file, component string, changes map[string]string) {
	t.Helper()
	assertRowClickContext(t, readScript(file, component), true, "")
	for from, to := range changes {
		if !strings.Contains(component, from) {
			t.Fatalf("change %q does not apply", from)
		}
		assertRowClickContext(t, readScript(file, strings.Replace(component, from, to, 1)), false, from+" -> "+to)
	}
}

func TestOutsideBackdropWithEscape(t *testing.T) {
	const component = `export function Modal({ open, setOpen }) {
  const panel = useRef(null)
  useEffect(() => {
    const onKey = (event) => { if (event.key === "Escape") setOpen(false) }
    document.addEventListener("keydown", onKey)
  }, [])
  return <div className="fixed inset-0" onClick={(event) => {
    if (panel.current && !panel.current.contains(event.target)) { setOpen(false) }
  }}><div ref={panel}>x</div></div>
}
`
	assertScriptChanges(t, "Modal.tsx", component, map[string]string{
		`event.key === "Escape"`: `event.key === "q"`,
	})
}

func TestShortcutMakesTheSameCall(t *testing.T) {
	const component = `export function Gallery() {
  useEffect(() => {
    const onKey = (e) => {
      if (e.key === 'ArrowRight') turn(1)
    }
    window.addEventListener('keydown', onKey)
  }, [])
  return <div onClick={() => turn(1)}><Icon /></div>
}
`
	assertScriptChanges(t, "Gallery.tsx", component, map[string]string{
		`'ArrowRight') turn(1)`:    `'ArrowRight') turn(-1)`,
		`if (e.key === 'ArrowRig`:  `if (e.metaKey && e.key === 'ArrowRig`,
		`window.addEventListener(`: `field.addEventListener(`,
		`e.key === 'ArrowRight'`:   `e.key === 'x'`,
	})
}

func TestEscapeHookMakesTheSameCall(t *testing.T) {
	const component = `export function Menu({ set, open }) {
  useEscapeToClose(open, () => { set(false) })
  return <div onClick={() => set(false)}><b>x</b></div>
}
`
	assertScriptChanges(t, "Menu.tsx", component, map[string]string{`{ set(false) })`: `{ set(true) })`})
}

func TestCursorPickThroughExposedHandle(t *testing.T) {
	const component = `export const List = forwardRef((props, ref) => {
  const [selected, setSelected] = useState(0)
  const pick = (index) => props.command(props.items[index])
  const down = () => setSelected((selected + 1) % props.items.length)
  const enter = () => { pick(selected) }
  useImperativeHandle(ref, () => ({ onKeyDown: ({ event }) => { if (event.key === 'Enter') enter(); if (event.key === 'ArrowDown') down() } }))
  return <ul>{props.items.map((item, index) => <li key={item} className={index === selected ? 'on' : ''} onClick={() => pick(index)}>{item}</li>)}</ul>
})
`
	assertScriptChanges(t, "List.tsx", component, map[string]string{
		`pick(selected) }`:     `log(selected) }`,
		`(selected + 1) %`:     `(other) %`,
		`index === selected ?`: `item.done ?`,
		`() => pick(index)}`:   `() => remove(index)}`,
	})
}

func TestCursorPickOfTheEntryOnEnter(t *testing.T) {
	const component = `export function Suggest({ items, onSelect, onClose }) {
  const [active, setActive] = useState(0)
  const onKeyDown = (e) => {
    if (e.key === "ArrowDown") { setActive((prev) => Math.min(prev + 1, items.length - 1)) }
    else if (e.key === "Enter") {
      let chosen = null
      chosen = items[active]
      onSelect(chosen, "q")
    }
  }
  return <div><input onKeyDown={onKeyDown} />{items.map((item, index) => <p key={item} className={index === active ? "on" : ""}
    onClick={() => { onSelect(item, "q"); onClose() }}>{item}</p>)}</div>
}
`
	assertScriptChanges(t, "Suggest.tsx", component, map[string]string{
		`onSelect(chosen, "q")`: `preview(chosen)`,
		`e.key === "Enter"`:     `e.metaKey && e.key === "Enter"`,
	})
}

func TestEditableRegionDelegatesClicks(t *testing.T) {
	const component = `export function Editor({ locked }) {
  return <div contentEditable={!locked} onClick={(e) => { if (e.target.closest("figure")) zoom(e.target) }}><p>x</p></div>
}
`
	assertScriptChanges(t, "Editor.tsx", component, map[string]string{
		`={!locked}`:         `={false}`,
		`={!locked} onClick`: `={editing} onClick`,
		`e.target.closest("figure")) zoom(e.target)`:   `e.detail) { setLocked(false); zoom(e.target) }`,
		`e.target.closest("figure")) zoom(e.target) }`: `e.detail) { link.target = "_blank" } }`,
		`contentEditable={!locked} `:                   ``,
		`(e.target.closest("figure")) zoom(e.target)`:  `(locked) zoom()`,
	})
}

// A list whose owner keeps the selected index may only change it by the same click, as a strip of thumbnails does.
func TestRowOfAListWithoutKeysStaysVisible(t *testing.T) {
	const component = `function Thumbnail({ image, isSelected, onSelect }: {
  image: Image; isSelected: boolean; onSelect: (image: Image) => void
}) {
  return <div className={isSelected ? "on" : ""} onClick={() => onSelect(image)}>{image.name}</div>
}
export function Strip({ images, selectedIndex, onSelect }: Props) {
  return <section>{images.map((image, i) => <Thumbnail key={image.id} image={image} isSelected={i === selectedIndex} onSelect={onSelect} />)}</section>
}
`
	assertRowClickContext(t, readScript("Strip.tsx", component), false, "")
}

func TestEscapeOfAnotherFunctionDoesNotCloseTheBackdrop(t *testing.T) {
	const component = `export function Modal({ setOpen, clear }) {
  const panel = useRef(null)
  useEffect(() => {
    const onKey = (event) => { if (event.key === "Escape") setOpen(false) }
    document.addEventListener("keydown", onKey)
  }, [])
  return <div className="fixed inset-0" onClick={(event) => {
    if (panel.current && !panel.current.contains(event.target)) setOpen(false)
  }}><div ref={panel}>x</div></div>
}
`
	assertScriptChanges(t, "Modal.tsx", component, map[string]string{`"Escape") setOpen(false)`: `"Escape") clear()`})
}

func TestEscapeHookOfAnotherActionDoesNotCloseTheBackdrop(t *testing.T) {
	const component = `export function Modal({ setOpen, clear }) {
  const panel = useRef(null)
  useEscapeKey(() => setOpen(false))
  return <div className="fixed inset-0" onClick={(event) => {
    if (panel.current && !panel.current.contains(event.target)) setOpen(false)
  }}><div ref={panel}>x</div></div>
}
`
	assertScriptChanges(t, "Modal.tsx", component, map[string]string{`useEscapeKey(() => setOpen(false))`: `useEscapeKey(clear)`})
}

func TestShortcutEndsWithItsListener(t *testing.T) {
	const component = `export function Panel({ setOpen, clear, field }) {
  useEffect(() => {
    const onKey = (e) => { if (e.key === 'Escape') { setOpen(false) } }
    const onResize = () => { measure() }
    window.addEventListener('keydown', onKey)
  }, [])
  return <div onClick={() => setOpen(false)}><Icon /></div>
}
`
	assertScriptChanges(t, "Panel.tsx", component, map[string]string{
		`{ setOpen(false) } }
    const onResize = () => { measure() }`: `{ clear() } }
    const onResize = () => { setOpen(false) }`,
		`{ setOpen(false) } }`:                       `{ clear() } else { setOpen(false) } }`,
		`if (e.key === 'Escape') { setOpen(false) }`: `if (e.key === 'b') { dock('left'); setOpen(false) }`,
	})
}

func TestShortcutHookListensOnThePage(t *testing.T) {
	const component = `export function Panel({ setOpen, field }) {
  const onKey = (e) => { if (e.key === 'Escape') setOpen(false) }
  useEventListener('keydown', onKey)
  return <div onClick={() => setOpen(false)}><Icon /></div>
}
`
	assertScriptChanges(t, "Panel.tsx", component, map[string]string{`'keydown', onKey)`: `'keydown', onKey, field)`})
}

func TestShortcutOfAFunctionTheLoopReplaces(t *testing.T) {
	const component = `export function Panels({ panels, toggle }) {
  useHotkeys('escape', () => toggle(false))
  return <section>{panels.map(({ id }) => <div key={id} onClick={() => toggle(false)}><Icon /></div>)}</section>
}
`
	assertScriptChanges(t, "Panels.tsx", component, map[string]string{
		`({ id })`:      `({ id, toggle })`,
		`  useHotkeys(`: `  const scope = useHotkeys(`,
	})
}

// Comments must not move a listener into the component above its own.
func TestShortcutBelowALongComment(t *testing.T) {
	const component = `export function Panel({ setOpen }) {
  return <div onClick={() => setOpen(false)}><Icon /></div>
}
/* The other panel is described here at length, because it needs an explanation that is longer than its code. */
export function Other({ setOpen }) {
  useHotkeys('escape', () => setOpen(false))
  return <p>x</p>
}
`
	assertRowClickContext(t, readScript("Panel.tsx", component), false, "")
}

func TestCursorPickComparesFurtherArguments(t *testing.T) {
	const component = `export function Suggest({ items, choose }) {
  const [active, setActive] = useState(0)
  const onKeyDown = (e) => {
    if (e.key === "ArrowDown") setActive((prev) => prev + 1)
    else if (e.key === "Enter") choose(items[active], "open")
  }
  return <div><input onKeyDown={onKeyDown} />{items.map((item, index) => <p key={item} className={index === active ? "on" : ""}
    onClick={() => choose(item, "open")}>{item}</p>)}</div>
}
`
	assertScriptChanges(t, "Suggest.tsx", component, map[string]string{`choose(item, "open")`: `choose(item, "remove")`})
}

func TestExposedHandleMustMoveTheHighlight(t *testing.T) {
	const component = `export const List = forwardRef(({ items, pick }, ref) => {
  const [active, setActive] = useState(0)
  const step = () => setActive(active + 1)
  useImperativeHandle(ref, () => ({ move() { step() }, pickActive() { pick(items[active]) } }))
  return <ul>{items.map((item, index) => <li key={item} className={index === active ? 'on' : ''} onClick={() => pick(item)}>{item}</li>)}</ul>
})
`
	assertScriptChanges(t, "List.tsx", component, map[string]string{`move() { step() }, `: ``})
}

func TestVueListKeysNeedTheEditorsMethod(t *testing.T) {
	const component = `<template>
  <ul><li v-for="(item, index) in items" :key="item" :class="{ on: index === active }" @click="pick(index)">{{ item }}</li></ul>
</template>
<script>
export default {
  data() { return { active: 0 } },
  methods: {
    onKeyDown({ event }) {
      if (event.key === 'ArrowDown') { this.active = this.active + 1; return true }
      if (event.key === 'Enter') { this.pick(this.active); return true }
    },
    pick(index) { this.command(this.items[index]) },
  },
}
</script>
`
	assertRowClickContext(t, template.TemplateDocument("List.vue", component, template.DialectVue, nil), true, "")
	unwired := strings.Replace(component, "onKeyDown({ event })", "onKeyDown(event)", 1)
	assertRowClickContext(t, template.TemplateDocument("List.vue", unwired, template.DialectVue, nil), false, "unwired")
}
