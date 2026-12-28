package coreautofocus_test

import "testing"

func TestBoxAroundACheckboxWithTheSameChange(t *testing.T) {
	variants(t, `function Cell({ checked, onCheckedChange }) {
  function onAreaClick(event) {
    event.stopPropagation();
    if (event.target instanceof Element && event.target.closest('[data-slot="checkbox"]')) {
      return;
    }
    onCheckedChange(checked !== true);
  }
  return <div className="hit" onClick={onAreaClick}>
    <Checkbox checked={checked} onCheckedChange={(value) => onCheckedChange(value === true)} aria-label="Select" />
  </div>;
}`, map[string]string{
		"onCheckedChange(checked !== true);": "onCheckedChange(checked !== true); openRow();",
		"onCheckedChange(value === true)":    "onCheckedChange(value !== true)",
		"checked={checked}":                  "checked={other}",
		"onCheckedChange(checked !== true)":  "onOpenChange(checked !== true)",
		` aria-label="Select"`:               "",
		"<Checkbox ":                         "<Checkbox tabIndex={-1} ",
		"<Checkbox checked":                  "<Checkbox disabled={locked} checked",
		"event.target instanceof Element && event.target.closest('[data-slot=\"checkbox\"]')": "checked === 'mixed'",
	}, jsxPage)
	variants(t, `<template><ul><li v-for="(option, index) in options" :key="option.value" @click="onRowClick(option, $event)">
  <Checkbox :model-value="isChecked(option)" :disabled="disabled || option.disabled" :aria-labelledby="labelId(index)" @update:model-value="onUpdate(option, $event)" />
  <b :id="labelId(index)">{{ option.label }}</b>
</li></ul></template>
<script setup lang="ts">
const setChecked = (option: Option, checked: boolean) => { emit('change', option, checked); track(option); }
const onRowClick = (option: Option, event: MouseEvent) => {
  if ((event.target as HTMLElement).closest('[data-slot="checkbox"]')) return
  if (disabled || option.disabled) return
  setChecked(option, !isChecked(option))
}
const onUpdate = (entry: Option, checked: boolean | 'indeterminate') => { setChecked(entry, checked === true) }
</script>`, map[string]string{
		"if (disabled || option.disabled) return": "if (disabled) return",
		"setChecked(entry, checked === true)":     "setChecked(first, checked === true)",
		"!isChecked(option))":                     "!isOpen(option))",
		`onUpdate(option, $event)"`:               `onUpdate(options[0], $event)"`,
	}, vuePage)
}

func TestTabButtonDrawnFromAWrittenArray(t *testing.T) {
	variants(t, `function App() {
  const [tab, setTab] = useState('home');
  const tabs = [
    { id: 'home', label: 'Home' },
    { id: 'notes', label: 'Notes' }
  ];
  return <header>
    <div onClick={() => { setTab('home'); }}><b>Logo</b></div>
    <nav>{tabs.map((entry) => (<button key={entry.id} onClick={() => setTab(entry.id)}>{entry.label}</button>))}</nav>
  </header>;
}`, map[string]string{
		"id: 'home'":                 "id: 'start'",
		"setTab(entry.id)":           "setTab(entry.label)",
		"onClick={() => setTab(entr": "onClick={() => openTab(entr",
		"{tabs.map(":                 "{wide && tabs.map(",
		"tabs.map(":                  "tabs.filter(isAllowed).map(",
		"<button key":                "<button disabled={entry.locked} key",
		"(entry) => (<button":        "(entry) => entry.shown && (<button",
		"const tabs = [":             "let tabs = [",
	}, jsxPage)
}
