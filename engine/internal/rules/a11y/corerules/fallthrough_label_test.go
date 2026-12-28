package corerules_test

import "testing"

func TestFallthroughFormLabel(t *testing.T) {
	const selectComp = "/app/src/components/Select.vue"
	const selectSource = `<template><select :value="normalizedValue"><slot /></select></template><script setup>import { computed } from 'vue'; const props = defineProps({ modelValue: String }); const normalizedValue = computed(() => props.modelValue ?? '');</script>`
	for name, tc := range map[string]struct {
		files      map[string]string
		contextual bool
	}{
		"all callers pass aria-label or matching label for": {
			files: map[string]string{
				"/app/package.json":         `{"dependencies":{"vue":"3.4.0"}}`,
				selectComp:                  selectSource,
				"/app/src/FilterView.vue":   `<template><Select aria-label="Status"><option>All</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
				"/app/src/SettingsView.vue": `<template><label :for="fieldId">Role</label><Select :id="fieldId"><option>Admin</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
			},
			contextual: true,
		},
		"one caller lacks label stays visible": {
			files: map[string]string{
				"/app/package.json":       `{"dependencies":{"vue":"3.4.0"}}`,
				selectComp:                selectSource,
				"/app/src/FilterView.vue": `<template><Select aria-label="Status"><option>All</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
				"/app/src/Unlabelled.vue": `<template><Select><option>All</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
			},
			contextual: false,
		},
		"inheritAttrs false stays visible": {
			files: map[string]string{
				"/app/package.json":       `{"dependencies":{"vue":"3.4.0"}}`,
				selectComp:                `<template><select :value="modelValue"><slot /></select></template><script>export default { inheritAttrs: false }</script>`,
				"/app/src/FilterView.vue": `<template><Select aria-label="Status"><option>All</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
			},
			contextual: false,
		},
		"id without matching label for stays visible": {
			files: map[string]string{
				"/app/package.json":       `{"dependencies":{"vue":"3.4.0"}}`,
				selectComp:                selectSource,
				"/app/src/FilterView.vue": `<template><label for="other">Role</label><Select id="role"><option>Admin</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
			},
			contextual: false,
		},
		"static for does not match dynamic id binding": {
			files: map[string]string{
				"/app/package.json":       `{"dependencies":{"vue":"3.4.0"}}`,
				selectComp:                selectSource,
				"/app/src/FilterView.vue": `<template><label for="role">Role</label><Select :id="role"><option>Admin</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
			},
			contextual: false,
		},
		"dynamic component binding stays visible": {
			files: map[string]string{
				"/app/package.json":       `{"dependencies":{"vue":"3.4.0"}}`,
				selectComp:                selectSource,
				"/app/src/FilterView.vue": `<template><Select aria-label="Status"><option>All</option></Select><component :is="Select" /></template><script setup>import Select from './components/Select.vue'</script>`,
			},
			contextual: false,
		},
		"static attribute prose mentioning component name is ignored": {
			files: map[string]string{
				"/app/package.json":       `{"dependencies":{"vue":"3.4.0"}}`,
				selectComp:                selectSource,
				"/app/src/FilterView.vue": `<template><Select aria-label="Select status"><option>All</option></Select></template><script setup>import Select from './components/Select.vue'</script>`,
			},
			contextual: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, tc.files, selectComp, "a11y-missing-form-label", tc.contextual)
		})
	}
}
