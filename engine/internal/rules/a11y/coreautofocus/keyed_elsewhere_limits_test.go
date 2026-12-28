package coreautofocus_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// Pages that look like a keyboard route to the click and are none.
func assertNoKeyedReason(t *testing.T, read func(source string) *template.MarkupDocument, pages map[string]string) {
	t.Helper()
	for name, page := range pages {
		findings := clickableFindings(read(page))
		if len(findings) == 0 {
			t.Errorf("%s: missing clickable finding", name)
			continue
		}
		for _, finding := range findings {
			found := finding.String("contextualReason")
			if slices.ContainsFunc([]string{escapeReason, openerReason, tabStopReason, cursorReason}, func(reason string) bool { return strings.HasPrefix(found, reason) }) {
				t.Errorf("%s: %q", name, found)
			}
		}
	}
}

func escapePage(keyCode, layer string) string {
	return `export function Panel({ abort, clear }) {
  const [open, setOpen] = useState(true)
  useEffect(() => {
    const onKey = (event) => {
      ` + keyCode + `
    }
    window.addEventListener('keydown', onKey)
  }, [])
  return <section>` + layer + `</section>
}
`
}

func TestEscapeThatDoesSomethingElse(t *testing.T) {
	const layer = `<div className="overlay" onClick={() => abort()} />`
	assertKeyedChanges(t, readComponent, escapeReason, escapePage(`if (event.key === 'Escape') { abort() }`, layer),
		map[string]string{`overlay`: `close-icon`})
	assertNoKeyedReason(t, readComponent, map[string]string{
		"leaves after its own work": escapePage("if (event.key === 'Escape') { clear(); return }\n      if (shortcuts.has(event.key)) { abort() }", layer),
		"else without braces":       escapePage("if (event.key === 'Escape') clear()\n      else abort()", layer),
		"negated list":              escapePage(`if (!['Escape', 'Shift'].includes(event.key)) { abort() }`, layer),
		"escaped text":              escapePage("const row = find(CSS.escape(event.key))\n      abort()", layer),
		"empty close icon":          escapePage(`if (event.key === 'Escape') { abort() }`, `<span className="x" aria-label="Close" onClick={() => abort()} />`),
		"entry of a loop": escapePage(`if (event.key === 'Escape') { abort() }`,
			`{cards.map(({ id, abort }) => <div key={id} className="overlay" onClick={() => abort()} />)}`),
		"dialog that keeps Escape back": escapePage(`track(event)`,
			`<Kit onEscapeKeyDown={(event) => event.preventDefault()}><div className="overlay" onClick={() => abort()} /></Kit>`),
	})
	assertNoKeyedReason(t, readVueFile, map[string]string{"field that clears itself": `<template>
  <input @keydown.esc="query = ''"><div class="overlay" @click="abort()"></div>
</template>
`})
}

func TestClosingFlagThatIsNotAboutFocus(t *testing.T) {
	page := func(parameter, click, key string) string {
		return `<template>
  <div class="overlay" v-if="open" @click="` + click + `"></div>
</template>
<script setup lang="ts">
function closeEditor(` + parameter + `) {
  if (` + parameter + `) store()
  open.value = false
}
function onKey(event) {
  if (event.key === 'Escape') {
    ` + key + `
  }
}
window.addEventListener('keydown', onKey)
</script>
`
	}
	assertNoKeyedReason(t, readVueFile, map[string]string{
		"saves or drops the text":   page("save", "closeEditor(true)", "closeEditor(false)"),
		"state named after closing": page("save", "setClosed(true)", "setClosed(false)"),
	})
}

func TestButtonThatCannotShutTheLayer(t *testing.T) {
	const layer = `{open && <div className="overlay" onClick={() => setOpen(null)} />}`
	component := func(button string) string {
		return `export function Menu() {
  const [open, setOpen] = useState(false)
  return <section>{ready && <ul className={gone ? 'hidden' : ''}>{rows.map(row => <li key={row}>` + button + `</li>)}</ul>}` + layer + `</section>
}
`
	}
	assertKeyedChanges(t, readComponent, openerReason, component(`<button onClick={() => setOpen(open === 1 ? null : 1)}>Menu</button>`),
		map[string]string{`setOpen(open === 1 ? null : 1)`: `setOpen(1)`})
	assertNoKeyedReason(t, readComponent, map[string]string{
		"button of another component": `export function Filter() {
  const [open, setOpen] = useState(false)
  return <ul className={gone ? 'hidden' : ''}>{ready && <li><button onClick={() => setOpen(open === 1 ? null : 1)}>Filter</button></li>}</ul>
}
` + component(``),
		"drawn only while closed":   component(`{!open && <button onClick={() => setOpen(open === 1 ? null : 1)}>Menu</button>}`),
		"other side of a condition": component(`{open ? <Panel /> : <button onClick={() => setOpen(open === 1 ? null : 1)}>Menu</button>}`),
		"disabled while open":       component(`<button disabled={open} onClick={() => setOpen(open === 1 ? null : 1)}>Menu</button>`),
		"hidden while open":         component(`<button className={open ? 'hidden' : 'menu'} onClick={() => setOpen(open === 1 ? null : 1)}>Menu</button>`),
	})
	assertNoKeyedReason(t, readVueFile, map[string]string{"v-else": `<template>
  <div :class="{ hidden: gone }"><aside v-if="open">x</aside><button v-else @click="open = open === 1 ? null : 1">Menu</button></div>
  <div v-if="open" class="overlay" @click="open = null"></div>
</template>
`})
}

func TestTabStopThatServesNoChosenItem(t *testing.T) {
	page := func(branch string) string {
		return `export class Tags extends React.Component {
	onTagsKey = (event) => {
		if (event.key === 'ArrowLeft') {
			this.active = this.active - 1
		}
		` + branch + `
	}
	render() {
		return <div tabIndex={0} onKeyDown={this.onTagsKey}>
			{this.props.tags.map(tag => <span key={tag} onClick={() => this.removeTag(tag)}></span>)}
		</div>
	}
}
`
	}
	assertKeyedChanges(t, readComponent, tabStopReason, page(`if (event.key === ' ') { this.removeTag(this.tags[this.active]) }`),
		map[string]string{`=== ' '`: `=== 'x'`})
	assertNoKeyedReason(t, readComponent, map[string]string{
		"always the last item": page(`if (event.key === 'Backspace') { this.removeTag(this.tags[this.tags.length - 1]) }`),
		"leaves on the key":    page("if (event.key === ' ') return\n\t\tthis.removeTag(this.tags[this.active])"),
		"asks for a modifier":  page(`if (event.key === ' ' && event.ctrlKey) { this.removeTag(this.tags[this.active]) }`),
	})
}

func TestEnterWithAModifierIsNoPlainPick(t *testing.T) {
	assertNoKeyedReason(t, readVueFile, map[string]string{"control and Enter": `<template>
  <input @keydown.down.prevent="down" @keydown.ctrl.enter="enter" />
  <ul><li v-for="(name, index) in names" :key="index" @click="select(index)" :class="{ on: index === highlighted }">{{ name }}</li></ul>
</template>
<script>
export default {
  methods: {
    down () {
      this.highlighted++
    },
    enter () {
      this.select(this.highlighted)
    },
  }
}
</script>
`})
}

func TestBoundKeyHandlerWithoutSpace(t *testing.T) {
	page := func(method, rest string) string {
		return `export class Nav extends Component {
  handleKey (tag, event) {
    ` + method + `
    this.pick(tag)
  }
  render () {
    return <a role='button' tabIndex={ 0 } onKeyDown={ this.handleKey.bind(this, 'a') } onClick={ this.pick.bind(this, 'a') }>a</a>
  }
}
` + rest
	}
	for name, source := range map[string]string{
		"leaves on Space":         page(`if (event.key === ' ') return`, ``),
		"a space in other text":   page(`if (event.key !== 'Enter') return; this.log([tag, 'x'].join(' '))`, ``),
		"declared by two classes": page(`if (event.key !== ' ') return`, "export class Other extends Component {\n  handleKey (tag, event) {\n    this.log(tag)\n  }\n}\n"),
	} {
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, readComponent(source)) {
			if _, hidden := finding.Get("contextualReason"); finding.RuleID() == "a11y-placeholder-link-action" && hidden {
				t.Errorf("%s: hidden", name)
			}
		}
	}
}
