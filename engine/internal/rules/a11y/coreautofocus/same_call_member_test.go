package coreautofocus_test

import (
	"strings"
	"testing"
)

func TestLinkDirectiveDoesMoreThanTheHandler(t *testing.T) {
	const page = `<main><li (click)="toggleMenu()">Cart</li><button (click)="toggleMenu()">Menu</button></main>`
	variants(t, page, map[string]string{
		"<li ":  `<li routerLink="/cart" `,
		"<li (": `<li [routerLink]="target" (`,
	}, plainPage)
}

func TestControlInAListThatMayBeEmpty(t *testing.T) {
	const page = `<template><main><p @click="addAll()">Add</p><ul><li><button @click="addAll()">Add all</button></li></ul></main></template>`
	assertClickReason(t, vuePage(page), "A named control beside")
	listed := strings.Replace(page, "<li>", `<li v-for="row in rows">`, 1)
	assertClickReason(t, vuePage(listed), "A named control in a list")
	assertClickReason(t, vuePage(strings.Replace(listed, ">Add all<", "><svg /><", 1)), "")
	assertClickReason(t, vuePage(strings.Replace(listed, "<button ", `<button v-if="ready" `, 1)), "")
	// Both stand in every entry of the same list.
	assertClickReason(t, vuePage(`<template><ul><li v-for="row in rows"><p @click="add(row)">Add</p><button @click="add(row)">Add</button></li></ul></template>`), "A named control beside")
}

func TestToggleThatRunsTwice(t *testing.T) {
	variants(t, `const Row = () => {
  const change = () => { setOpen((open) => !open); };
  return <div onClick={change}><b>Row</b><button onClick={(event) => { event.stopPropagation(); change(); }}>Show</button></div>;
};`, map[string]string{
		"event.stopPropagation(); ": "",
	}, jsxPage)
	stillReported(t, map[string]string{
		"the same function": `const Row = () => {
  const change = () => { setOpen((open) => !open); };
  return <div onClick={change}><b>Row</b><button onClick={change}>Show</button></div>;
};`,
		"a name that says it": `const Row = ({ toggleRow }) => <div onClick={toggleRow}><b>Row</b><button onClick={toggleRow}>Show</button></div>;`,
	}, jsxPage)
}

func TestControlHandedToAPartThatMayBeClosed(t *testing.T) {
	variants(t, `const Page = () => <div onClick={upload}><Empty footer={<Button onClick={(event) => { event.stopPropagation(); upload(); }}>Add</Button>} /></div>;`, map[string]string{
		"<Empty footer": "<DialogContent footer",
		"<Empty ":       "<ModalForm ",
		"footer=":       "rightDrawer=",
	}, jsxPage)
}

func TestMenuItemThatTabDoesNotReach(t *testing.T) {
	variants(t, `import { Menu } from 'antd';
const Bar = () => <Menu><p onClick={go}>Go</p><Menu.Item onClick={go}>Go</Menu.Item></Menu>;`, map[string]string{
		"'antd'": "'semantic-ui-react'",
	}, jsxPage)
}

func TestPanelButtonForSomethingElse(t *testing.T) {
	variants(t, `const Side = ({ item, rows }) => <div className="side" onClick={() => pick(item)}><div onClick={(event) => event.stopPropagation()}><button onClick={() => pick(item)}>Pick</button></div></div>;`, map[string]string{
		"<button onClick={() => pick(item)}>Pick</button>":  "{rows.map((item) => <button onClick={() => pick(item)}>Pick</button>)}",
		"<button onClick={() => pick(item)}>Pick</button><": "<Popover><PopoverContent><button onClick={() => pick(item)}>Pick</button></PopoverContent></Popover><",
	}, jsxPage)
	variants(t, `<main><div onclick="flip('side')"><div onclick="event.stopPropagation()"><button onclick="flip('side')">Flip</button></div></div></main>`, map[string]string{
		`flip('side')"><div`: `flip(this)"><div`,
	}, plainPage)
	stillReported(t, map[string]string{
		"the element itself": `<main><div onclick="flip(this)"><div onclick="event.stopPropagation()"><button onclick="flip(this)">Flip</button></div></div></main>`,
	}, plainPage)
}

func TestGuardOnAMemberOfTheComponent(t *testing.T) {
	const page = `<template><div><input type="checkbox" aria-label="On" :disabled="disabled" @click="save"><span @click="save">On</span></div></template>
<script setup>
const props = defineProps({ disabled: Boolean });
const save = () => {
  if (props.disabled) return;
  const next = compute();
  send(next);
};
</script>`
	variants(t, page, map[string]string{
		"if (props.disabled) return;": "if (props.locked) return;",
		`<div><input`:                 `<div v-for="disabled in rows"><input`,
	}, vuePage)
	assertClickContext(t, vuePage(strings.Replace(page, "props.disabled)", "disabled.value)", 1)), true)
	assertClickContext(t, vuePage(strings.Replace(page, "save = () =>", "save = (disabled) =>", 1)), false)
}
