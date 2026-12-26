package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestWrappersAroundAButtonDisabledWithTheirHandler(t *testing.T) {
	const guardedBranch = `<script setup>
const handleAdd = () => {
  if (!props.disabled && props.onAdd) {
    props.onAdd();
  }
};
</script>
<template><div @click="handleAdd"><VButton :disabled="disabled">Add</VButton></div></template>`
	const earlyReturn = `<script setup>
function toggle() {
    if (disabled) {
        return
    }
    emits('toggle')
}
</script>
<template><div @click="toggle"><span><button type="button" :disabled="disabled">Details</button></span></div></template>`
	checkFocusSamples(t, []focusSample{
		{"all the handler does stands in one branch", guardedBranch, map[string]string{
			`!props.disabled && props.onAdd`:              `!props.loading && props.onAdd`,
			"    props.onAdd();\n  }\n":                   "    props.onAdd();\n  }\n  track();\n",
			"props.onAdd();\n  }":                         "props.onAdd();\n  } else {\n    explain();\n  }",
			`:disabled="disabled">Add`:                    `:disabled="disabled" @click="preview">Add`,
			`props.disabled && props.onAdd`:               `props.disabled || props.onAdd`,
			`<div @click="handleAdd"><VButton`:            `<div @click="handleAdd"><VButton v-if="editable"`,
			`<VButton :disabled="disabled">Add</VButton>`: `<VButton :disabled="busy">Add</VButton>`,
		}},
		{"the handler returns first", earlyReturn, map[string]string{
			`if (disabled) {`:       `count()\n    if (disabled) {`,
			`<button type="button"`: `<button type="button" tabindex="-1"`,
		}},
	}, func(source string) *template.MarkupDocument {
		return template.TemplateDocument("add.vue", source, template.DialectVue, nil)
	})
}

func TestWrappersWhoseHandlerActsBeforeACallbackAsksTheFlag(t *testing.T) {
	const memoized = `<script setup>
const go = useCallback(async (event) => {
  if (busy) return
  run(event)
}, [busy])
</script>
<template><div @click="go"><button type="button" :disabled="busy">Go</button></div></template>`
	checkFocusSamples(t, []focusSample{
		{"the returning guard is the handler's own", memoized, map[string]string{
			`useCallback(async (event) => {`: `() => save().then(() => {`,
			`useCallback(`:                   `withTracking('go', `,
		}},
	}, func(source string) *template.MarkupDocument {
		return template.TemplateDocument("go.vue", source, template.DialectVue, nil)
	})
}
