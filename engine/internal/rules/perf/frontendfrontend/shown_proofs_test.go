package frontendfrontend

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestVueRowStateProofs(t *testing.T) {
	const template = `<template>
  <div v-for="row in rows"><input /></div>
  <div v-for="row in rows"><p>{{ row }}</p></div>
  <div v-for="(row, index) in params" :key="index"><input /></div>
  <div v-for="(row, index) in fields" :key="index"><input /></div>
</template>
<script setup>
const remove = (index) => params.value.splice(index, 1)
</script>`
	findings, _ := ScanVueTracking("/App.vue", template)
	var got []any
	for _, finding := range findings {
		reason, _ := finding.Get("confidenceReason")
		got = append(got, reason)
	}
	want := []any{evidence.UnkeyedStatefulRows, nil, evidence.MovedStatefulRows, nil}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestVueParenthesizedIndexKeys(t *testing.T) {
	for key, want := range map[string]int{
		"( (index) )":      1,
		"(row.id)":         0,
		"(index + row.id)": 0,
		"((index)":         0,
		"(index))":         0,
	} {
		source := `<template><div v-for="(row, index) in rows" :key="` + key + `"><input /></div></template>`
		findings, _ := ScanVueTracking("/App.vue", source)
		if len(findings) != want || want == 1 && findings[0].RuleID() != "vue-index-as-key" {
			t.Errorf("key %q: got %v, want %d index findings", key, findings, want)
		}
	}
}

func TestVueParenthesizedPositionState(t *testing.T) {
	for model, want := range map[string]int{
		"open[(index)]":     0,
		"row.open[(index)]": 1,
	} {
		source := `<template><input v-for="(row, index) in rows" :key="(index)" v-model="` + model + `" /></template>`
		findings, _ := ScanVueTracking("/App.vue", source)
		if len(findings) != want || want == 1 && findings[0].RuleID() != "vue-index-as-key" {
			t.Errorf("model %q: got %v, want %d index findings", model, findings, want)
		}
	}
}

func TestMovedRowsNeedTheSameList(t *testing.T) {
	const row = `<template><div v-for="(row, index) in form.items" :key="index"><input /></div></template>
<script setup>
`
	for script, moved := range map[string]bool{
		"form.items.splice(0, 1)":                                            true,
		"form.value.items.splice(0, 1)":                                      true,
		"export default { methods: { drop() { this.form.items.shift() } } }": true,
		"cart.items.splice(0, 1)":                                            false,
		"items.splice(0, 1)":                                                 false,
		"// form.items.splice(0, 1)":                                         false,
		"const hint = 'form.items.splice(0, 1)'":                             false,
		"function drop(form) { form.items.splice(0, 1) }":                    false,
		"function drop() { const form = read(); form.items.sort() }":         false,
	} {
		findings, _ := ScanVueTracking("/App.vue", row+script+"\n</script>")
		if len(findings) != 1 {
			t.Fatalf("%s: %d findings", script, len(findings))
		}
		if _, confirmed := findings[0].Get("confidenceReason"); confirmed != moved {
			t.Errorf("%s: confirmed=%v, want %v", script, confirmed, moved)
		}
	}
}

func TestFixedVueRowsKeepTheirState(t *testing.T) {
	for source, confirmed := range map[string]bool{
		"n in 5":           false,
		"(n, index) of 5":  false,
		"n in [1, 2, 3]":   false,
		"n in columns":     false,
		"n in count":       true,
		"row in rows":      true,
		"row in rows[5]":   true,
		"{ id } in rows":   true,
		"n in [first, id]": true,
	} {
		findings, _ := ScanVueTracking("/App.vue", `<template><ul><li v-for="`+source+`"><StarIcon /></li></ul></template>
<script setup>
const columns = 4
let count = 4
</script>`)
		if len(findings) != 1 {
			t.Fatalf("%s: %d findings", source, len(findings))
		}
		if _, got := findings[0].Get("confidenceReason"); got != confirmed {
			t.Errorf("%s: confirmed=%v, want %v", source, got, confirmed)
		}
	}
}
