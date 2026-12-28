package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	escapeReason  = "Pressing Escape"
	openerReason  = "This layer only shuts"
	tabStopReason = "A surrounding Tab stop"
	cursorReason  = "The arrow keys move"
	backdropShut  = "This is the backdrop of an overlay"
)

// The page is hidden for the given reason as written, and after every change that reason must be gone. Older checks may
// still read a changed page as a backdrop, which is not what these tests are about.
func assertKeyedChanges(t *testing.T, read func(source string) *template.MarkupDocument, reason, source string, changes map[string]string) {
	t.Helper()
	reasonOf := func(page string) string {
		findings := clickableFindings(read(page))
		if len(findings) == 0 {
			t.Fatal("missing clickable finding")
		}
		return findings[0].String("contextualReason")
	}
	if found := reasonOf(source); !strings.HasPrefix(found, reason) {
		t.Errorf("as written: reason %q, want %q", found, reason)
	}
	for from, to := range changes {
		if !strings.Contains(source, from) {
			t.Fatalf("change %q does not apply", from)
		}
		if found := reasonOf(strings.Replace(source, from, to, 1)); strings.HasPrefix(found, reason) {
			t.Errorf("after %q -> %q: still %q", from, to, found)
		}
	}
}

func readComponent(source string) *template.MarkupDocument { return readScript("Layer.tsx", source) }

func readVueFile(source string) *template.MarkupDocument {
	return template.TemplateDocument("Layer.vue", source, template.DialectVue, nil)
}

func TestHotkeyEscapeMakesTheSameDispatch(t *testing.T) {
	assertKeyedChanges(t, readComponent, escapeReason, `export function Preview() {
  useEffect(() => {
    const closePreview = () => { dispatch(closeMediaPreview()) }
    hotkeys('esc', closePreview)
  })
  return <div className="fixed inset-0" onClick={() => dispatch(closeMediaPreview())} />
}
`, map[string]string{
		`onClick={() => dispatch(closeMediaPreview())} />`: `onClick={() => dispatch(closeMediaPreview())}>❌</div>`,
		`hotkeys('esc'`:                     `hotkeys('left'`,
		`{ dispatch(closeMediaPreview()) }`: `{ dispatch(openMediaPreview()) }`,
	})
}

func TestEscapeRunsTheFunctionTheNamedHandlerRuns(t *testing.T) {
	assertKeyedChanges(t, readComponent, escapeReason, `export function Blocker(props) {
  const onKey = (e) => {
    if (e.key === 'Escape' && props.isActive) {
      props.abort();
    }
  };
  useEffect(() => { window.addEventListener('keydown', onKey) }, []);
  const handleClick = () => {
    if (!props.locked) {
      props.abort();
    }
  };
  return <div className={classes.modalBlocker} aria-label="Click to close" onClick={handleClick} />
}
`, map[string]string{
		"props.abort();\n    }\n  };\n  useEffect":    "props.save();\n    }\n  };\n  useEffect",
		`e.key === 'Escape'`:                          `e.key === 'Enter'`,
		"      props.abort();\n    }\n  };\n  return": "      props.abort();\n      track();\n    }\n  };\n  return",
	})
}

func TestEscapeClosesWithAnotherFocusFlag(t *testing.T) {
	assertKeyedChanges(t, readVueFile, escapeReason, `<template>
  <div class="picker-backdrop" v-if="open" @click="close(false)"></div>
</template>
<script setup lang="ts">
function close(returnFocus) {
  open.value = false
  if (returnFocus) select()
}
function onKey(event) {
  if (event.key === 'Escape') {
    close(true)
  }
}
window.addEventListener('keydown', onKey)
</script>
`, map[string]string{
		`close(true)`:            `toggle(true)`,
		`event.key === 'Escape'`: `event.key === 'Tab'`,
	})
}

func TestOpenerShutsItsLayer(t *testing.T) {
	assertKeyedChanges(t, readVueFile, openerReason, `<template>
  <div v-for="(row, i) in rows" :key="row.id" :class="{ hidden: row.gone }">
    <template v-if="playable">
      <button v-if="actions" @click.stop="openIdx = openIdx === i ? null : i" aria-label="More">m</button>
    </template>
  </div>
  <div v-if="openIdx !== null" class="fixed inset-0" @click="openIdx = null"></div>
</template>
`, map[string]string{
		`openIdx === i ? null : i`: `i`,
		`v-if="actions"`:           `v-if="!openIdx"`,
		`<button v-if`:             `<span v-if`,
		`v-if="openIdx !== null" `: ``,
	})
}

func TestTabStopRunsTheItemsFunction(t *testing.T) {
	assertKeyedChanges(t, readComponent, tabStopReason, `export class Tags extends React.Component {
	onTagsKey = (event) => {
		if (event.key === 'ArrowLeft') {
			this.current = this.previous()
		}
		else if (event.key === ' ') {
			this.removeTag(this.current)
		}
	}
	render() {
		return <div tabIndex={this.props.tags.size ? 0 : -1} onKeyDown={this.onTagsKey}>
			{this.props.tags.map(tag => <span key={tag} onClick={() => this.removeTag(tag)}></span>)}
		</div>
	}
}
`, map[string]string{
		`'ArrowLeft'`:                              `'Home'`,
		`this.removeTag(this.current)`:             `this.pick(this.current)`,
		`tabIndex={this.props.tags.size ? 0 : -1}`: `tabIndex={-1}`,
	})
}

func TestVueEnterModifierPicksTheHighlightedRow(t *testing.T) {
	assertKeyedChanges(t, readVueFile, cursorReason, `<template>
  <input @keydown.down.prevent="down" @keydown.enter.prevent="enter" />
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
`, map[string]string{
		`@keydown.enter.prevent`:        `@keydown.tab.prevent`,
		`this.select(this.highlighted)`: `this.submit()`,
	})
}

func TestBoundKeyHandlerOfAButtonAnchor(t *testing.T) {
	const source = `export class Nav extends Component {
  handleKey (tag, event) {
    if (event.key !== 'Enter' && event.key !== ' ') return
    this.pick(tag)
  }
  render () {
    return <a role='button' tabIndex={ 0 } onKeyDown={ this.handleKey.bind(this, 'a') } onClick={ this.pick.bind(this, 'a') }>a</a>
  }
}
`
	for contextual, page := range map[bool]string{true: source, false: strings.Replace(source, `&& event.key !== ' '`, ``, 1)} {
		var found bool
		for _, finding := range corerules.CheckMarkupInFileSystem(nil, readComponent(page)) {
			if finding.RuleID() != "a11y-placeholder-link-action" {
				continue
			}
			found = true
			if _, hidden := finding.Get("contextualReason"); hidden != contextual {
				t.Errorf("contextual=%v, want %v", hidden, contextual)
			}
		}
		if !found {
			t.Fatal("missing placeholder-link finding")
		}
	}
}

func TestOpenChangeOfFalseShutsABackdrop(t *testing.T) {
	assertKeyedChanges(t, readComponent, backdropShut, `export function Tray({ onOpenChange }) {
  return <Sheet open onOpenChange={onOpenChange}>
    <div className="fixed inset-0" onClick={() => onOpenChange(false)} />
  </Sheet>
}
`, map[string]string{`onOpenChange(false)`: `onOpenChange(true)`})
}
