package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestBackdropNamedHandlerWithDefaultPreventedEscape(t *testing.T) {
	const source = `export function Overlay({ dispatch, Actions, isOpen, children }) {
  const handleClose = () => {
    if (isOpen) {
      dispatch(Actions.closeModal());
    }
  };
  useEffect(() => {
    if (!isOpen) return;
    const onKeyDown = (event) => {
      if (event.key === "Escape" && !event.defaultPrevented) {
        dispatch(Actions.closeModal());
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [isOpen, dispatch]);
  return (
    <div className="panelHost" onClick={handleClose}>
      <div className="panelCard" onClick={(event) => event.stopPropagation()}>
        {children}
      </div>
    </div>
  );
}`
	variants(t, source, map[string]string{
		`event.key === "Escape" && !event.defaultPrevented`: `event.key !== "Escape" && !event.defaultPrevented`,
		`!event.defaultPrevented`:                           `!event.shiftKey`,
		`dispatch(Actions.closeModal());`:                   `dispatch(Actions.submitForm());`,
		`(event) => event.stopPropagation()`:                `(event) => { event.stopPropagation(); select(); }`,
	}, jsxPage)
}

func TestZeroArgPropCallbackWithDataAttrAndInnerButton(t *testing.T) {
	const source = `interface PickerProps {
  path: string;
  empty?: boolean;
  label: string;
  onPick: () => void;
}
export function FolderPicker({ path, empty = false, label, onPick }: PickerProps) {
  const handleButtonClick = (event: MouseEvent<HTMLButtonElement>) => {
    event.stopPropagation();
    onPick();
  };
  return (
    <div className="pickerBox" data-empty={empty || undefined} onClick={onPick}>
      <span>{path}</span>
      <button type="button" onClick={handleButtonClick}>{label}</button>
    </div>
  );
}`
	variants(t, source, map[string]string{
		`onPick: () => void;`: `onPick: (event: MouseEvent) => void;`,
		`onPick();`:           `onClear();`,
	}, jsxPage)
}

func TestVueSiblingToggleBoundToSameDottedState(t *testing.T) {
	const switchSource = `<script setup lang="ts">
const props = defineProps<{ modelValue: boolean; disabled?: boolean }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()
function toggle() {
  if (props.disabled) return
  emit('update:modelValue', !props.modelValue)
}
</script>
<template>
  <button type="button" role="switch" :aria-checked="modelValue" :disabled="disabled" @click="toggle" />
</template>`
	const divSource = `<script setup lang="ts">
import AppSwitch from '@/components/common/AppSwitch.vue'
</script>
<template>
  <div class="row">
    <div
      :class="store.busy ? 'opacity-40 pointer-events-none' : 'cursor-pointer'"
      @click="store.autoSave = !store.autoSave"
    >
      <span>Auto save</span>
    </div>
    <AppSwitch v-model="store.autoSave" :disabled="store.busy" aria-label="Auto save" />
  </div>
</template>`
	check := func(t *testing.T, form, sw string) bool {
		t.Helper()
		fs := vfstest.FromMap(map[string]string{
			"/repo/src/components/common/AppSwitch.vue": sw,
		}, true)
		doc := template.TemplateDocument("/repo/src/components/Form.vue", form, template.DialectVue, nil)
		doc.SourcePath = "/repo/src/components/Form.vue"
		for _, f := range corerules.CheckMarkupInFileSystem(fs, doc) {
			if f.RuleID() == "a11y-clickable-non-interactive" {
				return f.String("contextualReason") != ""
			}
		}
		t.Fatalf("expected a11y-clickable-non-interactive finding")
		return false
	}
	if !check(t, divSource, switchSource) {
		t.Errorf("expected sibling bound switch to hide label div click")
	}
	// Real problems that must stay visible.
	cases := []struct {
		name string
		form string
		sw   string
	}{
		{"different state", replaceOne(divSource, `v-model="store.autoSave"`, `v-model="store.other"`), switchSource},
		{"different disabled condition", replaceOne(divSource, `:disabled="store.busy"`, `:disabled="store.locked"`), switchSource},
		{"static disabled", replaceOne(divSource, `:disabled="store.busy"`, `disabled`), switchSource},
		{"missing accessible name", replaceOne(divSource, ` aria-label="Auto save"`, ``), switchSource},
		{"non-toggle component", divSource, `<template><div @click="emit('update:modelValue', !props.modelValue)" /></template>`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if check(t, tc.form, tc.sw) {
				t.Errorf("%s: expected finding to stay visible", tc.name)
			}
		})
	}
}

func replaceOne(s, old, new string) string {
	for i := 0; i+len(old) <= len(s); i++ {
		if s[i:i+len(old)] == old {
			return s[:i] + new + s[i+len(old):]
		}
	}
	panic("missing target: " + old)
}
