package corerules_test

import "testing"

func TestVueFieldThatHoldsBackItsLabel(t *testing.T) {
	const page = "/p/src/Field.vue"
	const label, autofill = "a11y-missing-form-label", "a11y-input-missing-autocomplete"
	const model = `<script setup>const model = defineModel()</script>`
	const field = `<template><input v-model="model" type="text"></template>`
	declaring := func(props string) string {
		return `<script setup lang="ts">` + props + ` const model = defineModel();</script>` + field
	}
	example := func(name, source string, contextual bool) projectExample {
		return projectExample{name, page, label, map[string]string{page: source}, contextual}
	}
	checkProjects(t, []projectExample{
		example("no props", model+field, true),
		example("other props", declaring(`defineProps<{ size?: string; invalid?: boolean }>();`), true),
		example("label prop", declaring(`defineProps<{ size?: string; label?: string }>();`), false),
		example("aria label prop", declaring("const props = withDefaults(defineProps<{\n  size?: string\n  ariaLabel?: string\n}>(), { size: 'm' });"), false),
		example("id prop", declaring(`defineProps({ id: { type: String, default: '' } });`), false),
		example("title in a list", declaring(`defineProps(['size', 'title']);`), false),
		example("quoted name", declaring(`defineProps<{ 'aria-label'?: string }>();`), false),
		example("typed props", declaring(`interface Props extends Sizes { label?: string } defineProps<Props>();`), false),
		example("options API", `<script>export default { props: { value: String, label: String }, emits: ['input'] }</script><template><input :value="modelValue"></template>`, false),
		example("labels of the options", declaring(`defineProps<{ options: { id: string; label: string }[] }>();`), true),
		example("label of another type", declaring(`interface Choice { label: string } defineProps<{ options: Choice[] }>();`), true),
		example("label in a comment", declaring("defineProps<{\n  /** Size,\n   label: see the caller */\n  size?: string\n}>();"), true),
		example("label in a value", declaring(`defineProps({ size: String }); const texts = { label: 'Size' };`), true),
		example("props of another file", declaring(`import type { FieldProps } from './types'; defineProps<FieldProps>();`), true),
		example("comment beside it", model+`<template><!-- callers name it --><input v-model="model" type="text"></template>`, true),
		example("text beside it", model+`<template>Amount <input v-model="model" type="text"></template>`, false),
		example("text after it", model+`<template><input v-model="model" type="text"> kg</template>`, false),
		example("in a loop", model+`<template><input v-for="row in rows" v-model="model" type="text"></template>`, false),
		example("element beside it", model+`<template><input v-model="model" type="text"><p>kg</p></template>`, false),
		example("component beside it", model+`<template><FieldLabel /><input v-model="model" type="text"></template>`, false),
		example("attributes kept back", declaring(`defineOptions({ inheritAttrs: false });`), false),
		{"autocomplete beside a label prop", page, autofill, map[string]string{page: `<script setup>defineProps(['label', 'modelValue'])</script><template><input type="email" name="email" v-model="modelValue"></template>`}, true},
	})
}
