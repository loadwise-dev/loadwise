package coreautofocus_test

import "testing"

func TestHandlerThatLooksForAMarkedButton(t *testing.T) {
	variants(t, `function Actions() {
  return <p><button type="button" data-action="save">Save</button></p>
}
function Bar({ rows }) {
  const onBarClick = (event) => {
    const hit = event.target.closest('[data-action]');
    if (!hit) return;
    run(hit.dataset.action);
  };
  return <div onClick={onBarClick}><Actions /><b>x</b></div>
}`, map[string]string{
		`<button type="button" data-action="save">Save</button>`: `<span data-action="save">Save</span>`,
		`<button type="button"`:                                  `<button type="button" tabIndex={-1}`,
		`<b>x</b>`:                                               `<i data-action="open">x</i>`,
		"if (!hit) return;":                                      "if (!hit) select(rows);",
		"    if (!hit) return;":                                  "    select(rows);\n    if (!hit) return;",
	}, jsxPage)
}

func TestHandlerThatLooksForACreatedButton(t *testing.T) {
	variants(t, `<template><div ref="log" @click="copy"><p v-html="html" /></div></template>
<script>
export default {
  methods: {
    decorate(block) {
      const mark = document.createElement('button');
      mark.className = 'copy-code';
      block.appendChild(mark);
    },
    copy(event) {
      const target = event.target;
      if (target.matches('.copy-code')) {
        this.write(target.parentElement.textContent);
      }
    },
  },
}
</script>
`, map[string]string{
		"createElement('button')":        "createElement('div')",
		"target.matches('.copy-code')":   "target.matches('.copy-line')",
		"      const target = event.tar": "      this.select();\n      const target = event.tar",
	}, vuePage)
}

func TestHandlerThatWalksUpToALink(t *testing.T) {
	variants(t, `function Article({ html }) {
  const onBodyClick = (event) => {
    let node = event.target;
    while (node && node.tagName !== 'A') {
      node = node.parentElement;
    }
    if (node?.href) {
      event.preventDefault();
      open(node.href);
    }
  };
  return <div onClick={onBodyClick}><Body html={html} /></div>
}`, map[string]string{
		"node?.href":      "node?.title",
		"    }\n  };":     "    } else {\n      open(html);\n    }\n  };",
		"= event.target;": "= document.body;",
	}, jsxPage)
}

func TestHandlerThatOnlyDropsTheSelectionBesideTheContent(t *testing.T) {
	variants(t, `function Board({ cards }) {
  const onBoardClick = (event) => {
    if (!event.target.closest('.card')) {
      setSelected(null);
    }
  };
  return <div onClick={onBoardClick}><Cards cards={cards} /></div>
}`, map[string]string{
		"setSelected(null);": "setSelected(cards[0]);",
		"setSelected(null)":  "openCard(null)",
		"if (!event":         "if (event",
		"    }\n  };":        "    }\n    addCard();\n  };",
	}, jsxPage)
}

func TestHandlerThatOnlyBlocksTheClick(t *testing.T) {
	variants(t, `<template><table><tr><td @click="onCell(column, $event)"><Value :value="value" /></td></tr></table></template>
<script setup>
function onCell(column, event) {
  if (column.isCheckbox && event.target.type !== 'checkbox') {
    event.preventDefault()
    event.stopPropagation()
  }
}
</script>
`, map[string]string{
		"    event.preventDefault()": "    column.toggle()",
		"event.stopPropagation()":    "event.stopPropagation(edit(column))",
		"  }\n}":                     "  } else {\n    edit(column)\n  }\n}",
	}, vuePage)
}
