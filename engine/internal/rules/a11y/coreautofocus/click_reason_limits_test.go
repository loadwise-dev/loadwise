package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

type clickCase struct {
	name, source string
	document     func(string) *template.MarkupDocument
}

func replaced(source, from, to string) string { return strings.Replace(source, from, to, 1) }

func assertStaysVisible(t *testing.T, cases []clickCase) {
	t.Helper()
	for _, visible := range cases {
		t.Run(visible.name, func(t *testing.T) { assertClickContext(t, visible.document(visible.source), false) })
	}
}

const listPage = `function App({ rows }) {
  const [tab, setTab] = useState('home');
  const tabs = [{ id: 'home', label: 'Home' }, { id: 'notes', label: 'Notes' }];
  return <header>
    <div onClick={() => setTab('home')}><b>Logo</b></div>
    <nav>NAV</nav>
  </header>;
}`

func TestListedButtonsThatMayNotShow(t *testing.T) {
	button := `<button key={entry.id} onClick={() => setTab(entry.id)}>{entry.label}</button>`
	assertStaysVisible(t, []clickCase{
		{"the list stands in another list", replaced(listPage, "NAV", `{rows.map((row) => <p key={row}>{tabs.map((entry) => (`+button+`))}</p>)}`), jsxPage},
		{"the callback leaves out some entries", replaced(listPage, "NAV", `{tabs.map((entry) => { if (entry.locked) return null; return `+button+`; })}`), jsxPage},
		{"the callback leaves out some entries by a choice", replaced(listPage, "NAV", `{tabs.map((entry) => entry.locked ? null : `+button+`)}`), jsxPage},
		{"the array loses an entry", replaced(replaced(listPage, "NAV", `{tabs.map((entry) => (`+button+`))}`), "  return <header>", "  if (guest) tabs.shift();\n  return <header>"), jsxPage},
		{"the entry is overwritten", replaced(replaced(listPage, "NAV", `{tabs.map((entry) => (`+button+`))}`), "label: 'Home' }", "label: 'Home', ...own }"), jsxPage},
	})
}

const checkRow = `<template><ul><li v-for="option in options" :key="option.value" @click="onRowClick(option, $event)">
  <Checkbox :model-value="isChecked(option)" :disabled="option.disabled" :aria-label="option.label" @update:model-value="onUpdate(option, $event)" />
</li></ul></template>
<script setup lang="ts">
const setChecked = (option: Option, checked: boolean) => { emit('change', option, checked); }
const onRowClick = (option: Option, event: MouseEvent) => {
  GUARD
  setChecked(option, !isChecked(option))
}
const onUpdate = (entry: Option, checked: boolean) => { setChecked(entry, checked) }
</script>`

func TestBoxWhoseClickAndCheckboxDiffer(t *testing.T) {
	disabledGuard := "if (option.disabled) return\n"
	assertClickContext(t, vuePage(replaced(checkRow, "GUARD", disabledGuard+`if (event.target.closest('button')) return`)), true)
	const nativeCell = `function Cell({ checked, store }) {
  return <div onClick={(event) => { if (event.target.closest('input')) return; store.write(id, !checked); }}><input type="checkbox" aria-label="Pick" checked={checked} onChange={(event) => store.write(id, event.target.checked)} /></div>;
}`
	assertClickContext(t, jsxPage(nativeCell), true)
	nativeRow := replaced(replaced(checkRow, "<Checkbox :model-value", `<input type="checkbox" :checked`), `@update:model-value="onUpdate(option, $event)"`, `@change="onUpdate(option, $event.target.checked)"`)
	assertClickContext(t, vuePage(replaced(nativeRow, "GUARD", disabledGuard+`if (event.target.closest('input')) return`)), true)
	assertStaysVisible(t, []clickCase{
		{"acts only on the checkbox", replaced(checkRow, "GUARD", disabledGuard+`if (!event.target.closest('[data-slot="checkbox"]')) return`), vuePage},
		{"leaves out something else", replaced(checkRow, "GUARD", disabledGuard+`if (event.target.closest('.drag-handle')) return`), vuePage},
		{"the click works while the checkbox is disabled", replaced(checkRow, "GUARD", "if (option.disabled && locked) return\n"+`if (event.target.closest('button')) return`), vuePage},
		{"the click works only while the checkbox is disabled", replaced(checkRow, "GUARD", "if (!option.disabled) return\n"+`if (event.target.closest('button')) return`), vuePage},
		{"a native checkbox hands over the event", replaced(nativeCell, "event.target.checked", "event"), jsxPage},
		{"a native checkbox is no button", replaced(nativeRow, "GUARD", disabledGuard+`if (event.target.closest('button')) return`), vuePage},
	})
}

func TestPostponingNamesOfTheProject(t *testing.T) {
	assertClickContext(t, vuePage(`<template><div @click="go"><input ref="field" aria-label="Code" /></div></template>
<script setup>
import { nextTick } from 'vue';
const field = ref(null);
async function go() { await nextTick(); field.value.focus(); }
</script>`), true)
	assertClickContext(t, vuePage(`<template><div @click="go"><input ref="field" aria-label="Code" /></div></template>
<script>
export default {
  methods: {
    async go() {
      await this.$nextTick();
      this.$refs.field.focus();
    },
    tick() { this.count += 1; }
  }
}
</script>`), true)
	assertStaysVisible(t, []clickCase{
		{"an imported tick", `<template><div @click="go"><input ref="field" aria-label="Code" /></div></template>
<script setup>
import { tick } from './clock';
const field = ref(null);
async function go() { await tick(); field.value.focus(); }
</script>`, vuePage},
		{"a method called tick", `<template><div @click="go"><input ref="field" aria-label="Code" /></div></template>
<script>
export default {
  methods: {
    async go() {
      await this.tick();
      this.$refs.field.focus();
    },
    tick() { this.count += 1; }
  }
}
</script>`, vuePage},
		{"a method that the template calls", `<template><div @click="tick(); $refs.field.focus()"><input ref="field" aria-label="Code" /></div></template>
<script>
export default { methods: { tick() { this.count += 1; } } }
</script>`, vuePage},
	})
}

func TestOpenerThatOnlyOpens(t *testing.T) {
	assertStaysVisible(t, []clickCase{
		{"asks for the closed state", `const Bar = ({ open, onOpenChange }) => <div>
  <button onClick={() => !open && onOpenChange(!open)}>Menu</button>
  {open && <div className="fixed inset-0" onClick={() => onOpenChange(false)} />}
</div>;`, jsxPage},
		{"another number closes", `function Panel({ open, onClose }) {
  useEffect(() => {
    window.addEventListener('keydown', (event) => { if (event.keyCode !== 27) { onClose(); } });
  }, []);
  return open && <div className="fixed inset-0" onClick={onClose}><div onClick={(event) => event.stopPropagation()}><Form /></div></div>;
}`, jsxPage},
	})
}

func TestHelpersThatDoMoreThanLookUp(t *testing.T) {
	page := `function openLinkOf(event) {
  HELPER
}
function Text({ html }) {
  return <div onClick={(event) => { if (openLinkOf(event)) return; HERE }}><Body html={html} /></div>
}`
	lookup := `const link = event.target.closest('a[href]'); if (!link) return false; open(link.href); return true;`
	assertClickContext(t, jsxPage(replaced(replaced(page, "HELPER", lookup), "HERE", "")), true)
	assertStaysVisible(t, []clickCase{
		{"acts after the helper", replaced(replaced(page, "HELPER", lookup), "HERE", "openMenu();"), jsxPage},
		{"acts before the lookup", replaced(replaced(page, "HELPER", "count(event); "+lookup), "HERE", ""), jsxPage},
		{"looks for a card", replaced(replaced(page, "HELPER", replaced(lookup, "a[href]", ".card")), "HERE", ""), jsxPage},
		{"gives the event another value", replaced(replaced(page, "HELPER", "event = window.lastEvent; "+lookup), "HERE", ""), jsxPage},
		{"falls back to the row", replaced(replaced(page, "HELPER", "const link = event.target.closest('a[href]') || row; if (!link) return false; open(link.href); return true;"), "HERE", ""), jsxPage},
		{"catches", replaced(replaced(page, "HELPER", "try { "+lookup+" } catch { openMenu(); }"), "HERE", ""), jsxPage},
		{"a wrapper that also tracks", `function tracked(run) { return (event) => { event.stopPropagation(); track('click'); run(event); }; }
function Card({ open }) { const onCard = tracked(open); return <div onClick={onCard}>Card</div>; }`, jsxPage},
		{"a wrapper that only runs the handler", `function quiet(run) { return (event) => { event.stopPropagation(); run(event); }; }
function Card({ open }) { return <div onClick={quiet(open)}>Card</div>; }`, jsxPage},
	})
}
