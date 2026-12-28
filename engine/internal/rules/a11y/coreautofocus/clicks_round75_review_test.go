package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func parseScriptMarkup(file, source string, kind core.ScriptKind) *template.MarkupDocument {
	parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/r/" + file, Path: tspath.Path("/r/" + file)}, source, kind)
	return a11ycore.JSXDocument(parsed, file)
}

func TestZeroArgCallbackReviewCounterexamples(t *testing.T) {
	isHidden := func(t *testing.T, file, source string, kind core.ScriptKind) bool {
		t.Helper()
		for _, f := range corerules.CheckMarkupInFileSystem(nil, parseScriptMarkup(file, source, kind)) {
			if f.RuleID() == "a11y-clickable-non-interactive" {
				return f.String("contextualReason") != ""
			}
		}
		t.Fatalf("expected a11y-clickable-non-interactive finding in %s", file)
		return false
	}

	t.Run("other interface zero-arg prop must not hide event-taking prop", func(t *testing.T) {
		const source = `interface OtherProps {
  onPick: () => void;
}
interface PickerProps {
  path: string;
  onPick: (event: MouseEvent) => void;
}
export function FolderPicker({ path, onPick }: PickerProps) {
  return (
    <div className="pickerBox" data-path={path} onClick={onPick}>
      <span>{path}</span>
      <button type="button" onClick={onPick}>Browse</button>
    </div>
  );
}`
		if isHidden(t, "Picker.tsx", source, core.ScriptKindTSX) {
			t.Errorf("expected finding to stay visible when another interface declares onPick as () => void")
		}
	})

	t.Run("object literal arrow must not count as zero-arg TS signature", func(t *testing.T) {
		const source = `const defaults = { onPick: () => { return; } };
export function FolderPicker({ path, onPick }) {
  return (
    <div className="pickerBox" data-path={path} onClick={onPick}>
      <span>{path}</span>
      <button type="button" onClick={onPick}>Browse</button>
    </div>
  );
}`
		if isHidden(t, "Picker.jsx", source, core.ScriptKindJSX) {
			t.Errorf("expected finding to stay visible for object literal arrow in .jsx")
		}
	})

	t.Run("commented zero-arg signature must not hide prop", func(t *testing.T) {
		const source = `// onPick: () => void;
export function FolderPicker({ path, onPick }: { path: string; onPick: (e: MouseEvent) => void }) {
  return (
    <div className="pickerBox" data-path={path} onClick={onPick}>
      <span>{path}</span>
      <button type="button" onClick={onPick}>Browse</button>
    </div>
  );
}`
		if isHidden(t, "Picker.tsx", source, core.ScriptKindTSX) {
			t.Errorf("expected finding to stay visible when zero-arg signature is only in a comment")
		}
	})
}

func TestVueToggleReviewCounterexamples(t *testing.T) {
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

	const form = `<script setup lang="ts">
import AppSwitch from '@/components/common/AppSwitch.vue'
</script>
<template>
  <div class="row">
    <div @click="store.autoSave = !store.autoSave">
      <span>Auto save</span>
    </div>
    <AppSwitch v-model="store.autoSave" aria-label="Auto save" />
  </div>
</template>`

	t.Run("static disabled inside imported vue toggle", func(t *testing.T) {
		const sw = `<script setup lang="ts">
const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()
function toggle() { emit('update:modelValue', !props.modelValue) }
</script>
<template>
  <button type="button" role="switch" disabled :aria-checked="modelValue" @click="toggle" />
</template>`
		if check(t, form, sw) {
			t.Errorf("expected finding to stay visible when imported switch is statically disabled")
		}
	})

	t.Run("commented-out switch markup and emit in imported vue file", func(t *testing.T) {
		const sw = `<script setup lang="ts">
const props = defineProps<{ modelValue: boolean }>()
// emit('update:modelValue', !props.modelValue)
</script>
<template>
  <!-- <button type="button" role="switch" /> -->
  <div @click="noop" />
</template>`
		if check(t, form, sw) {
			t.Errorf("expected finding to stay visible when switch markup and emit are commented out")
		}
	})

	t.Run("v-model:otherProp must not match update:modelValue", func(t *testing.T) {
		const sw = `<script setup lang="ts">
const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()
function toggle() { emit('update:modelValue', !props.modelValue) }
</script>
<template>
  <button type="button" role="switch" :aria-checked="modelValue" @click="toggle" />
</template>`
		otherForm := replaceOne(form, `v-model="store.autoSave"`, `v-model:other="store.autoSave"`)
		if check(t, otherForm, sw) {
			t.Errorf("expected finding to stay visible for v-model:other")
		}
	})

	t.Run("conditional sibling toggle with different v-if stays visible", func(t *testing.T) {
		const sw = `<script setup lang="ts">
const props = defineProps<{ modelValue: boolean }>()
const emit = defineEmits<{ (e: 'update:modelValue', v: boolean): void }>()
function toggle() { emit('update:modelValue', !props.modelValue) }
</script>
<template>
  <button type="button" role="switch" :aria-checked="modelValue" @click="toggle" />
</template>`
		condForm := replaceOne(form, `<AppSwitch v-model="store.autoSave"`, `<AppSwitch v-if="canEdit" v-model="store.autoSave"`)
		if check(t, condForm, sw) {
			t.Errorf("expected finding to stay visible when sibling toggle is behind v-if")
		}
	})
}

func TestBackdropNamedHandlerReviewCounterexamples(t *testing.T) {
	isHidden := func(t *testing.T, source string) bool {
		t.Helper()
		for _, f := range corerules.CheckMarkupInFileSystem(nil, parseScriptMarkup("Overlay.tsx", source, core.ScriptKindTSX)) {
			if f.RuleID() == "a11y-clickable-non-interactive" {
				return f.String("contextualReason") != ""
			}
		}
		t.Fatalf("expected a11y-clickable-non-interactive finding")
		return false
	}

	t.Run("named handler with extra side effect stays visible", func(t *testing.T) {
		const source = `export function Overlay({ dispatch, Actions, isOpen, children, trackClose }) {
  const handleClose = () => {
    if (isOpen) {
      dispatch(Actions.closeModal());
    }
    trackClose();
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
		if isHidden(t, source) {
			t.Errorf("expected finding to stay visible when named handler has a second side effect")
		}
	})

	t.Run("escape handler with negated extra guard stays visible", func(t *testing.T) {
		const source = `export function Overlay({ dispatch, Actions, isOpen, isPinned, children }) {
  const handleClose = () => {
    if (isOpen) {
      dispatch(Actions.closeModal());
    }
  };
  useEffect(() => {
    if (!isOpen) return;
    const onKeyDown = (event) => {
      if (event.key === "Escape" && !event.defaultPrevented && !isPinned) {
        dispatch(Actions.closeModal());
      }
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [isOpen, isPinned, dispatch]);
  return (
    <div className="panelHost" onClick={handleClose}>
      <div className="panelCard" onClick={(event) => event.stopPropagation()}>
        {children}
      </div>
    </div>
  );
}`
		if isHidden(t, source) {
			t.Errorf("expected finding to stay visible when Escape handler also requires !isPinned")
		}
	})
}
