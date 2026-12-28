package coreautofocus_test

import "testing"

func TestFocusThatMovesAfterTheNextDraw(t *testing.T) {
	variants(t, `<template><div ref="root" @click="focusField"><h1>Scan</h1><input ref="field" v-model="code" /></div></template>
<script setup>
const field = ref(null);
function mayTakeFocus() {
  const active = document.activeElement;
  if (!active) return true;
  return Boolean(root.value?.contains(active));
}
function focusField() {
  nextTick(() => {
    if (mayTakeFocus()) field.value.focus({ preventScroll: true });
  });
}
</script>`, map[string]string{
		"field.value.focus({ preventScroll: true })": "openCamera()",
		"if (!active) return true;":                  "if (!active) return openCamera();",
		`<input ref="field"`:                         `<input ref="field" tabindex="-1"`,
		"nextTick(() => {":                           "later(() => {",
		"const field =":                              "const nextTick = (run) => { save(); run(); };\nconst field =",
		"  });\n}\n</script>":                        "  });\n  save();\n}\n</script>",
	}, vuePage)
	variants(t, `<template><div><input ref="field" :value="value" /><span @click="showValue">Click to view</span></div></template>
<script>
export default {
  methods: {
    async showValue() {
      await this.$nextTick();
      let field = this.$refs.field;
      field.focus();
    }
  }
}
</script>`, map[string]string{
		"await this.$nextTick()": "await this.save()",
		"field.focus();":         "field = this.$refs.other; field.focus();",
	}, vuePage)
}
