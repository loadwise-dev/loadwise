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

func paletteDocument(source string) *template.MarkupDocument {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/palette.tsx", Path: "/r/palette.tsx"}, source, core.ScriptKindTSX)
	return a11ycore.JSXDocument(file, "palette.tsx")
}

const keyedPalette = `function Palette({ results, recent, open }) {
  const [active, setActive] = useState(0)
  const onKeyDown = (event) => {
    if (event.key === 'ArrowDown') {
      setActive(active + 1)
    } else if (event.key === 'Enter' && active >= 0) {
      const chosen = results[active]
      open(chosen.id)
    }
  }
  return <section><input onKeyDown={onKeyDown} />
    {results.map((item, index) => <div key={item.id} className={index === active ? 'on' : ''} onClick={() => open(item.id)}>{item.name}</div>)}
  </section>
}`

const keyedSuggestions = `<script setup>
function keys(event) {
  if (event.key === "ArrowDown") {
    selected.value++;
  } else if (event.key === "Enter") {
    choose(matches.value[selected.value]);
  }
}
</script>
<template><input @keydown="keys" /><p v-for="(match, i) in matches" :class="{ on: i === selected }" @click="choose(match)">{{ match }}</p></template>`

func TestRowsTheArrowKeysAndEnterChoose(t *testing.T) {
	checkFocusSamples(t, []focusSample{
		{"a highlighted row of the list Enter opens from", keyedPalette, map[string]string{
			`onClick={() => open(item.id)}`:    `onClick={() => remove(item.id)}`,
			`open(chosen.id)`:                  `open(chosen.name)`,
			`results.map(`:                     `recent.map(`,
			`className={index === active`:      `className={item.pinned`,
			`'Enter' && active >= 0`:           `'Enter' && event.metaKey`,
			`'ArrowDown'`:                      `'PageDown'`,
			`<input onKeyDown={onKeyDown} />`:  `<input />`,
			`const chosen = results[active]`:   `const chosen = results.find(pinned)`,
			`} else if (event.key === 'Enter'`: `} else if (event.key === 'Tab'`,
			`onClick={() => open(item.id)}>`:   `onClick={() => { open(item.id); track() }}>`,
			`event.key === 'Enter' && active`:  `event.key === 'Escape' && active`,
		}},
	}, paletteDocument)
	checkFocusSamples(t, []focusSample{
		{"a Vue suggestion", keyedSuggestions, map[string]string{
			`choose(matches.value[`:           `choose(history.value[`,
			`:class="{ on: i === selected }"`: `:class="{ on: match.on }"`,
		}},
	}, func(source string) *template.MarkupDocument {
		return template.TemplateDocument("suggest.vue", source, template.DialectVue, nil)
	})
}

func TestRowsTheKeysDoNotChoose(t *testing.T) {
	for _, edit := range [][2]string{
		{`event.key === 'Enter' &&`, `event.metaKey && event.key === 'Enter' &&`},
		{`const chosen = results[active]`, `submit()
    } else if (event.key === 'Delete') {
      const chosen = results[active]`},
		{`<input onKeyDown={onKeyDown} />`, `<input />{/* <input onKeyDown={onKeyDown} /> */}`},
		{`results[active]`, `results[0]`},
		{`results.map(`, `results.map((item, index) => item)}{recent.filter(Boolean).map(`},
	} {
		assertClickContext(t, paletteDocument(strings.Replace(keyedPalette, edit[0], edit[1], 1)), false)
	}
}

func TestVueListenersThatNeverGetEnter(t *testing.T) {
	for _, listener := range []string{`<input @keydown.esc="keys" />`, `<!-- <input @keydown="keys" /> --><input />`} {
		source := strings.Replace(keyedSuggestions, `<input @keydown="keys" />`, listener, 1)
		assertClickContext(t, template.TemplateDocument("suggest.vue", source, template.DialectVue, nil), false)
	}
}

func TestAnotherComponentsRows(t *testing.T) {
	const plain = `
function Plain({ results, open, active }) {
  return <ul>{results.map((item, index) => <li className={index === active ? 'on' : ''} onClick={() => open(item.id)}>{item.name}</li>)}</ul>
}`
	source := strings.Replace(keyedPalette, "onClick={() => open(item.id)}>", "onClick={null}>", 1) + plain
	assertClickContext(t, paletteDocument(source), false)
}

func TestManyKeyedRowsStayFast(t *testing.T) {
	row := `{results.map((item, index) => <div className={index === active ? 'on' : ''} onClick={() => open(item.id)}>{item.name}</div>)}
`
	source := strings.Replace(keyedPalette, "  </section>", strings.Repeat(row, 4000)+"  </section>", 1)
	start := time.Now()
	assertClickContext(t, paletteDocument(source), true)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("4000 rows took %s", elapsed)
	}
}
