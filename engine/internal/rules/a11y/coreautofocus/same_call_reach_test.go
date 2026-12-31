package coreautofocus_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func assertClickReason(t *testing.T, document *template.MarkupDocument, start string) {
	t.Helper()
	findings := clickableFindings(document)
	if len(findings) == 0 {
		t.Fatal("no finding")
	}
	reason := findings[0].String("contextualReason")
	if start == "" && reason != "" || !strings.HasPrefix(reason, start) {
		t.Errorf("reason %q, want %q", reason, start)
	}
}

func TestSameCallOnAnotherElementIsAnotherAction(t *testing.T) {
	stillReported(t, map[string]string{
		"the element itself": `<main><p onclick="openMenu(this)">Menu</p><button onclick="openMenu(this)">Menu</button></main>`,
		"its id":             `<main><p id="a" onclick="show(event.target.id)">A</p><button id="b" onclick="show(event.target.id)">B</button></main>`,
	}, plainPage)
	variants(t, `<main><p onclick="openMenu('a')">Menu</p><button onclick="openMenu('a')">Menu</button></main>`, map[string]string{
		`<button `:     `<button tabindex="-1" `,
		`>Menu</butto`: `><x-icon></x-icon></butto`,
		`<button o`:    `<button class="hidden" o`,
	}, plainPage)
}

func TestControlOfAnotherScopeIsAnotherAction(t *testing.T) {
	stillReported(t, map[string]string{
		"entry of a list": `const Page = ({ rows, item }) => <main>
  <ul>{rows.map((item) => <li onClick={() => open(item)}>{item.name}</li>)}</ul>
  <button onClick={() => open(item)}>Open</button>
</main>;`,
		"another component": `const Row = ({ open }) => <li onClick={open}>Row</li>;
const Bar = ({ open }) => <button onClick={open}>Open</button>;`,
	}, jsxPage)
	stillReported(t, map[string]string{
		"a list beside the button": `<template><main><p v-for="item in rows" @click="open(item)">{{ item.name }}</p><button @click="open(item)">Open</button></main></template>`,
	}, vuePage)
}

func TestInnerControlThatMayNotShow(t *testing.T) {
	variants(t, `const Row = ({ busy }) => <div onClick={onSelect}><b>Row</b><button onClick={onSelect}>Select</button></div>;`, map[string]string{
		"<button onClick={onSelect}>Select</button>": "<DropdownMenu><DropdownMenuContent><Button onClick={onSelect}>Select</Button></DropdownMenuContent></DropdownMenu>",
		"<button ":       "<button className={busy ? 'hidden' : 'block'} ",
		"<button o":      "<button tabIndex={-1} o",
		">Select</butto": "><Check /></butto",
	}, jsxPage)
}

func TestMenuItemMakesTheCallOfItsRow(t *testing.T) {
	const row = `const Page = ({ rows, busy }) => <table><tbody>{rows.map(({ code }) => <tr key={code} onClick={() => edit(code)}>
  <td>{code}</td>
  <td onClick={(event) => event.stopPropagation()}><DropdownMenu>
    <DropdownMenuTrigger asChild><button type="button" aria-label="More"><DotsIcon /></button></DropdownMenuTrigger>
    <DropdownMenuContent align="end"><DropdownMenuItem onClick={() => edit(code)}>Edit</DropdownMenuItem></DropdownMenuContent>
  </DropdownMenu></td></tr>)}</tbody></table>;`
	assertClickReason(t, jsxPage(row), "An item in a menu")
	for name, change := range map[string][2]string{
		"menu without a trigger":     {`<DropdownMenuTrigger asChild><button type="button" aria-label="More"><DotsIcon /></button></DropdownMenuTrigger>`, ""},
		"trigger without a name":     {` aria-label="More"`, ""},
		"trigger out of reach":       {`<button type="button"`, `<button type="button" tabIndex={-1}`},
		"trigger that is off":        {`<button type="button"`, `<button type="button" disabled={busy}`},
		"hidden trigger":             {`<button type="button"`, `<button type="button" className="hidden"`},
		"trigger that may be absent": {`<button type="button" aria-label="More"><DotsIcon /></button>`, `{busy && <button type="button" aria-label="More"><DotsIcon /></button>}`},
		"another entry":              {`<DropdownMenuItem onClick={() => edit(code)}`, `<DropdownMenuItem onClick={() => edit(rows[0].code)}`},
		"another action":             {`<DropdownMenuItem onClick={() => edit(code)}`, `<DropdownMenuItem onClick={() => remove(code)}`},
		"item that may be absent":    {`<DropdownMenuItem onClick={() => edit(code)}>Edit</DropdownMenuItem>`, `{busy && <DropdownMenuItem onClick={() => edit(code)}>Edit</DropdownMenuItem>}`},
		"item that is off":           {`<DropdownMenuItem `, `<DropdownMenuItem disabled `},
		"submenu":                    {`<DropdownMenuItem onClick={() => edit(code)}>Edit</DropdownMenuItem>`, `<DropdownMenuSub><DropdownMenuItem onClick={() => edit(code)}>Edit</DropdownMenuItem></DropdownMenuSub>`},
	} {
		if !strings.Contains(row, change[0]) {
			t.Fatalf("%s: nothing to change", name)
		}
		t.Run(name, func(t *testing.T) { assertClickReason(t, jsxPage(strings.Replace(row, change[0], change[1], 1)), "") })
	}
	assertClickReason(t, jsxPage(strings.ReplaceAll(row, "DropdownMenu", "ContextMenu")), "")
}

func TestReasonDoesNotClaimANameThatIsMissing(t *testing.T) {
	const row = `const Row = () => <div onClick={onSelect}><b>Row</b><button onClick={onSelect}>Select</button></div>;`
	assertClickReason(t, jsxPage(row), "A named control inside the element")
	assertClickReason(t, jsxPage(strings.Replace(row, "Select<", `<svg><path d="M0 0" /></svg><`, 1)), "A control without a name")
	// Nobody reports the name of a button that holds an icon component, so the click is what is left to report.
	assertClickReason(t, jsxPage(strings.Replace(row, "Select<", "<CheckIcon /><", 1)), "")
	// The component draws what this file does not show.
	assertClickReason(t, jsxPage(strings.Replace(row, "<button onClick={onSelect}>Select</button>", "<CloseButton onClick={onSelect} />", 1)), "A component that the keyboard operates")
	assertClickReason(t, jsxPage(strings.Replace(row, "<button onClick={onSelect}>Select</button>", `<IconButton icon="check" onClick={onSelect} />`, 1)), "")
	assertClickReason(t, jsxPage(strings.Replace(row, "<button onClick={onSelect}>Select</button>", "<IconButton onClick={onSelect}><CheckIcon /></IconButton>", 1)), "")
}

func TestComponentWhoseCodeShowsNoName(t *testing.T) {
	const page = `const Close = 1;
const CloseButton = ({ onClick }) => <button onClick={onClick}><X /></button>;
const Row = () => <div onClick={onSelect}><b>Row</b><CloseButton onClick={onSelect} /></div>;`
	assertClickReason(t, jsxPage(page), "")
	assertClickReason(t, jsxPage(strings.Replace(page, "<button ", `<button aria-label="Close" `, 1)), "A named control inside")
}

func TestButtonOutOfReachOnlyWhileTheFunctionReturns(t *testing.T) {
	variants(t, `function Field({ disabled }) {
  const toggle = useCallback(() => {
    if (disabled) return;
    const next = compute();
    setOpen(next);
  }, [disabled]);
  return <div onClick={toggle}><b>x</b><button aria-label="Open" tabIndex={disabled ? -1 : 0} onClick={(e) => { e.stopPropagation(); toggle(); }}><i /></button></div>;
}`, map[string]string{
		"if (disabled) return;":        "if (disabled) { log(); return; }",
		"if (disabled) return;\n":      "if (locked) return;\n",
		"tabIndex={disabled ? -1 : 0":  "tabIndex={disabled ? 0 : -1",
		"tabIndex={disabled ? -1 : 0}": "tabIndex={disabled ? -1 : -2}",
	}, jsxPage)
	variants(t, `function Field({ busy }) {
  const save = () => { if (busy) return; const next = compute(); send(next); };
  return <div><p onClick={save}>Save</p><button disabled={busy} onClick={save}>Save</button></div>;
}`, map[string]string{
		"if (busy) return; const next = compute();": "const next = compute(); if (busy) return;",
		"const save = () => { if":                   "const save = (busy) => { if",
	}, jsxPage)
}

func TestHandlerThatNamesTheClickedElement(t *testing.T) {
	variants(t, `function Row({ onToggle }) {
  const toggleRow = (event) => {
    const target = event.target as Element;
    if (target.closest("button, a")) return;
    onToggle();
  };
  return <div onClick={toggleRow}><b>x</b><Button onClick={onToggle}>Fold</Button></div>;
}`, map[string]string{
		"onToggle();":                 "onToggle(target);",
		"event.target as Element":     "findRow(event)",
		"if (target.closest(\"button": "if (!target.closest(\"p",
	}, jsxPage)
}

func TestOwnAreaOfABackdropDoesWhatItsButtonDoes(t *testing.T) {
	variants(t, `<template><article @click.self="skipRating"><section><h3>Rate</h3><button @click="skipRating">Cancel</button></section></article></template>`, map[string]string{
		`<button @click="skipRating">`: `<button @click="rate">`,
		`<button @click`:               `<button v-if="ready" @click`,
		`.self`:                        `.self.ctrl`,
	}, vuePage)
	// The text belongs to the panel, not to the layer around it.
	variants(t, `<template><div class="fixed inset-0" @click="skipRating"><div @click.stop><h3>Rate</h3><button @click="skipRating">Cancel</button></div></div></template>`, map[string]string{
		`<button `: `<button hidden `,
		`<button @click="skipRating">Cancel</button>`: `<button @click="rate">Save</button>`,
	}, vuePage)
}

func TestTranslationDirectiveNamesTheButton(t *testing.T) {
	variants(t, `<template><div><p @click="review"><StarIcon /></p><UiButton @click="review"><span v-t="'button.review'" /></UiButton></div></template>`, map[string]string{
		`<span v-t="'button.review'" />`: `<StarIcon />`,
	}, vuePage)
}

func TestControlHandedToAPartOfTheComponent(t *testing.T) {
	variants(t, `const Page = () => <div onClick={upload}><Empty actions={<Button onClick={(e) => { e.stopPropagation(); upload(); }}>Add</Button>} /></div>;`, map[string]string{
		"<Empty ":  "<Dropdown ",
		"actions=": "content=",
		">Add<":    "><Plus /><",
	}, jsxPage)
}

func TestPanelWithAButtonForTheAreaAroundIt(t *testing.T) {
	const layer = `const Side = ({ flip }) => <div className="side" onClick={flip}><div onClick={(event) => event.stopPropagation()}>{wide && <FlatButton onClick={flip}><X /></FlatButton>}</div></div>;`
	variants(t, layer, map[string]string{
		"<FlatButton ":           "<FlatButton hidden ",
		"<FlatButton o":          "<FlatButton tabIndex={-1} o",
		`<div onClick={(`:        `<div style={{ display: "none" }} onClick={(`,
		`"side" onClick={flip}>`: `"side" onClick={flip}><b>{skill.name}</b>`,
	}, jsxPage)
	assertClickContext(t, jsxPage(strings.Replace(layer, "<div onClick={(", "<div style={drag.style} onClick={(", 1)), true)
	assertClickContext(t, jsxPage(strings.Replace(layer, `"side" onClick={flip}>`, `"fixed inset-0" onClick={flip}><p>{file.name}</p>`, 1)), true)
}

func TestControlThatDoesLessThanTheClick(t *testing.T) {
	const page = `<template><div><p @click="review">Review</p><UiButton @click="review">Review</UiButton></div></template>`
	variants(t, page, map[string]string{
		"<UiButton @click": "<UiButton @click.once",
		"<UiButton ":       "<UiButton hidden ",
	}, vuePage)
	assertClickContext(t, vuePage(strings.Replace(page, "<p @click=", "<p @click.native=", 1)), true)
	const row = `const Row = () => <div onClick={() => pick(true)}><b>Row</b><Checkbox aria-label="Row" checked={on} onChange={() => pick(true)} /></div>;`
	variants(t, row, map[string]string{"<Checkbox ": "<Checkbox readOnly "}, jsxPage)
}

func TestControlLeftOutWhileTheFunctionDoesNothing(t *testing.T) {
	variants(t, `<script setup>
const toggle = (group) => {
  if (hasRows(group)) opened.value = { ...opened.value, [group.id]: !isOpen(group) };
};
</script>
<template><section v-for="group in groups" :key="group.id"><div @click="toggle(group)"><b>{{ group.title }}</b><UiButton v-if="hasRows(group)" aria-label="Open" @click.stop="toggle(group)" /></div></section></template>`, map[string]string{
		"if (hasRows(group)) opened": "if (hasRows(group)) log(); opened",
		"toggle = (group)":           "toggle = (entry)",
		`v-if="hasRows(group)"`:      `v-if="isOpen(group)"`,
	}, vuePage)
}
