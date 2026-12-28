package coreautofocus_test

import "testing"

func TestClickOnAFunctionWithoutCode(t *testing.T) {
	variants(t, `function Row({ name }) {
  const pick = () => {
    // later
  }
  return <div onClick={pick}><b>{name}</b></div>
}`, map[string]string{
		"// later":       "select(name)",
		"Row({ name })":  "Row({ name, pick })",
		"onClick={pick}": "onClick={() => { pick(); select(name) }}",
		"const pick = () => {\n    // later\n  }": "let pick = () => {}\n  pick = select",
	}, jsxPage)
	variants(t, `<template><div @click="record">Record</div></template>
<script>
export default {
  methods: {
    record() {},
  },
}
</script>
`, map[string]string{"record() {}": "record() { this.start() }"}, vuePage)
}
