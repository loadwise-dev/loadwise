package coreautofocus_test

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// assertChanges reads the component once as written, where the click is explained, and once with each change, where
// it is not.
func assertChanges(t *testing.T, file string, dialect template.TemplateDialect, component string, changes map[string]string) {
	t.Helper()
	assertRowClickContext(t, template.TemplateDocument(file, component, dialect, nil), true, "")
	for from, to := range changes {
		source := strings.Replace(component, from, to, 1)
		if source == component {
			t.Fatalf("change %q does not apply", from)
		}
		assertRowClickContext(t, template.TemplateDocument(file, source, dialect, nil), false, from+" -> "+to)
	}
}

func TestCardRepeatsItsRadio(t *testing.T) {
	const component = `<script setup>
const selectType = (type) => {
  if (busy.value) return
  resetType.value = type
}
</script>
<template>
  <RadioGroup v-model="resetType">
    <div class="card" @click="selectType('chat')">
      <RadioGroupItem value="chat" id="chat" />
      <span>Chat</span>
    </div>
  </RadioGroup>
</template>
`
	assertChanges(t, "Reset.vue", template.DialectVue, component, map[string]string{
		`value="chat" id`:          `value="all" id`,
		`v-model="resetType"`:      `v-model="otherType"`,
		`"resetType">`:             `"resetType" disabled>`,
		`v-model="resetType">`:     `v-model="resetType" :disabled="locked">`,
		`<RadioGroupItem value`:    `<RadioGroupItem disabled value`,
		"resetType.value = type\n": "resetType.value = type\n  submit()\n",
		`<RadioGroupItem`:          `<Badge`,
	})
}

func TestCardLeavesWithItsDisabledRadioGroup(t *testing.T) {
	const component = `<script setup>
const pick = (type) => {
  if (busy.value) return
  mode.value = type
}
</script>
<template>
  <RadioGroup v-model="mode" :disabled="busy">
    <div @click="pick('chat')"><RadioGroupItem value="chat" /></div>
  </RadioGroup>
</template>
`
	assertChanges(t, "Busy.vue", template.DialectVue, component, map[string]string{`:disabled="busy"`: `:disabled="locked"`})
}

func TestCardRepeatsItsNativeRadio(t *testing.T) {
	const component = `<template>
  <div class="card" @click="mode = 'limited'">
    <input v-model="mode" type="radio" value="limited" />
    <span>Limited</span>
  </div>
</template>
`
	assertChanges(t, "Limit.vue", template.DialectVue, component, map[string]string{
		`value="limited"`: `value="unlimited"`,
		`type="radio"`:    `type="text"`,
		`v-model="mode"`:  `v-model="other"`,
	})
}

func TestIconRepeatsEnterInTheFieldBesideIt(t *testing.T) {
	const component = `<template>
  <div class="bar">
    <input v-model="query" @keyup.enter="search" />
    <span class="icon" @click="search"></span>
  </div>
</template>
`
	assertChanges(t, "Search.vue", template.DialectVue, component, map[string]string{
		`@keyup.enter="search"`:      `@keyup.ctrl.enter="search"`,
		`@keyup.enter="search" />`:   `@keyup.esc="search" />`,
		`<input v-model`:             `<input disabled v-model`,
		`@click="search"`:            `@click="clear"`,
		`<input v-model="query"`:     `<input type="checkbox"`,
		`<input v-model="query" @ke`: `<input v-if="editing" v-model="query" @ke`,
	})
}

func TestIconRepeatsEnterCaseOfTheFieldsHandler(t *testing.T) {
	const component = `<template>
  <section>
    <div><div contenteditable="true" @keydown="onKey"></div></div>
    <span class="icon" @click.stop="submit"></span>
  </section>
</template>
<script>
export default {
  methods: {
    onKey (e) {
      switch (e.code) {
        case 'Enter':
        case 'NumpadEnter':
          this.submit(e);
          break;
      }
    },
  },
}
</script>
`
	assertChanges(t, "Select.vue", template.DialectVue, component, map[string]string{
		"this.submit(e);": "this.close(e);",
		"case 'NumpadEnter':\n          this.submit(e);": "case 'NumpadEnter':\n          break;\n        case 'Tab':\n          this.submit(e);",
	})
}

func TestEnterThatSearchesOnlySometimesDoesNotCount(t *testing.T) {
	handler := "e => { if (e.key === 'Enter' && !e.shiftKey) search() }"
	for to, contextual := range map[string]bool{
		handler:                              true,
		"e => e.key === 'Enter' && search()": true,
		"e => { if (e.isComposing) return; if (e.key === 'Enter') search() }": true,
		"e => { if (e.key === 'Enter' && e.ctrlKey) search() }":               false,
		"e => { if (e.key === 'Enter' && open) search() }":                    false,
		"e => { if (open && e.key === 'Enter') search() }":                    false,
		"e => { if (e.key === 'Enter') { if (open) search() } }":              false,
		"e => { e.key === 'Enter' ? submit() : search() }":                    false,
		"e => { if (!open) return; if (e.key === 'Enter') search() }":         false,
	} {
		source := "export const S = () => (<div><input onKeyDown={" + to + "} /><span onClick={search}>x</span></div>)"
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/s.tsx", Path: "/r/s.tsx"}, source, core.ScriptKindTSX)
		assertRowClickContext(t, a11ycore.JSXDocument(file, "s.tsx"), contextual, to)
	}
}

func TestEnterSearchStaysFastOnALongList(t *testing.T) {
	rows := strings.Repeat("<li><span @click=\"select\">x</span></li>\n", 6000)
	document := template.TemplateDocument("List.vue", "<template><div><ul>"+rows+"</ul></div></template>", template.DialectVue, nil)
	start := time.Now()
	clickableFindings(document)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Errorf("6000 rows took %v", elapsed)
	}
}

func TestHeadlessMenuItemClicksItsChild(t *testing.T) {
	const component = `import { Menu } from '@headlessui/react'
export const Bots = () => (
  <Menu.Items>
    <Menu.Item>
      <div onClick={() => choose(id)}>Bot</div>
    </Menu.Item>
  </Menu.Items>
)
`
	for from, to := range map[string]string{
		"":                  "",
		`@headlessui/react`: `./menu`,
		`<Menu.Item>`:       `<Menu.Item as="li">`,
		`import { Menu }`: `import { Menu } from 'antd'
import { Menu as Actions }`,
	} {
		source := strings.Replace(component, from, to, 1)
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/bots.tsx", Path: "/r/bots.tsx"}, source, core.ScriptKindTSX)
		assertRowClickContext(t, a11ycore.JSXDocument(file, "bots.tsx"), from == "", from)
	}
}
