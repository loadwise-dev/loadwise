package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func angularPage(source string) *template.MarkupDocument {
	return template.TemplateDocument("row.component.html", source, template.DialectAngular, nil)
}

func plainPage(source string) *template.MarkupDocument {
	return template.TemplateDocument("page.html", source, template.DialectHTML, nil)
}

func TestInnerButtonBehindTheConditionOfTheClick(t *testing.T) {
	variants(t, `function Row({ item, renaming, admin }) {
  return <div onClick={() => { if (renaming !== item.id) choose(item.id); }}>
    {renaming === item.id ? <input /> : <><span>{item.size}</span><button aria-label="Choose" onClick={() => choose(item.id)}><Icon /></button></>}
  </div>;
}`, map[string]string{
		"if (renaming !== item.id) choose": "choose",
		"{renaming === item.id ?":          "{admin ?",
		"onClick={() => choose(item.id)}":  "onClick={() => remove(item.id)}",
		` aria-label="Choose"`:             "",
		"<button":                          "<button disabled",
		"<button ":                         "<button hidden ",
	}, jsxPage)
}

func TestControlInEitherBranchMakesTheCall(t *testing.T) {
	variants(t, `const Player = ({ playing, admin }) => <figure>
  <div onClick={() => { player.current.swap(); }}><Picture /></div>
  {playing ? <button title="Pause" onClick={() => player.current.swap()} /> : <button title="Play" onClick={() => player.current.swap()} />}
</figure>;`, map[string]string{
		`: <button title="Play" onClick={() => player.current.swap()} />`: ": null",
		`title="Play" onClick={() => player.current.swap()}`:              `title="Play" onClick={() => player.current.load()}`,
	}, jsxPage)
}

func TestNamedStyleOfTheButtonMustNotHideIt(t *testing.T) {
	variants(t, `const cell = { padding: 4 };
const Table = ({ rows }) => rows.map((row) => <tr onClick={() => toggle(row.id)}>
  <td style={cell}><IconButton aria-label="Expand" onClick={(event) => { event.stopPropagation(); toggle(row.id); }}><Arrow /></IconButton></td>
</tr>);`, map[string]string{
		"{ padding: 4 }": "{ display: size }",
		"= { padding":    "= { ...shared, padding",
		"const cell":     "let cell",
		"style={cell}":   "style={imported}",
	}, jsxPage)
}

func TestSpreadBehindTheHandlerMayReplaceIt(t *testing.T) {
	variants(t, `const Row = ({ sheet, label }) => <li>
  {sheet.shown && <span onClick={sheet.available ? () => sheet.show() : undefined}>{label}</span>}
  {sheet.available && <Button {...sheet.trigger} aria-label="Settings" onClick={() => sheet.show()} />}
</li>;`, map[string]string{
		`{...sheet.trigger} aria-label="Settings" onClick={() => sheet.show()}`: `aria-label="Settings" onClick={() => sheet.show()} {...sheet.trigger}`,
		"{sheet.available &&":              "{sheet.admin &&",
		"sheet.available ? () =>":          "true ? () =>",
		"<Button {...sheet.trigger}":       `<Button {...sheet.trigger} as="span"`,
		`<Button {...sheet.trigger} aria-`: `<Button {...sheet.trigger} data-`,
	}, jsxPage)
}

func TestCheckboxReportsTheStateTheRowSets(t *testing.T) {
	variants(t, `const Settings = ({ toggles }) => toggles.map((toggle) => (
  <div key={toggle.id} onClick={() => toggle.onChange(!toggle.checked)}>
    <Label htmlFor={toggle.id}>{toggle.label}</Label>
    <Checkbox id={toggle.id} checked={toggle.checked} onCheckedChange={(checked) => toggle.onChange(checked === true)} />
  </div>
));`, map[string]string{
		"checked={toggle.checked}":          "checked={toggle.other}",
		"toggle.onChange(checked === true)": "toggle.onChange(checked === false)",
		"htmlFor={toggle.id}":               "htmlFor={toggle.name}",
	}, jsxPage)
}

func TestLoopOfTheRowGivesTheButtonItsEntry(t *testing.T) {
	const source = `<template><ul>
  <li v-for="(row, index) in rows" :key="row.id" @click="playable && play(row, index)">
    <button v-if="playable" @click.stop="play(row, index)" :aria-label="row.title"><i /></button>
  </li>
</ul></template>`
	variants(t, source, map[string]string{
		`v-if="playable"`:                     `v-if="admin"`,
		`v-if="playable" `:                    `v-else `,
		`@click.stop="play(row, index)"`:      `@click.stop="play(other, index)"`,
		` :aria-label="row.title"`:            "",
		`<button v-if="playable"`:             `<button v-for="row in others"`,
		`<li v-for="(row, index) in rows"`:    `<li v-for="(row, index) in rows" @click.capture.stop`,
		`<button v-if="playable" @click.stop`: `<button v-if="playable" @click.right`,
	}, vuePage)
	// The button of another row is not this row's.
	assertClickContext(t, vuePage(`<template><section>
  <p v-for="row in rows" @click="play(row)">{{ row.title }}</p>
  <button @click="play(row)">Play</button>
</section></template>`), false)
}

func TestInnerControlThatRunsATogglingCallTwice(t *testing.T) {
	variants(t, `<template><li @click="emit('toggle', column.id)">
  <OCheckbox :model-value="shown" :aria-label="column.name" @update:model-value="emit('toggle', column.id)" @click.stop />
</li></template>`, map[string]string{" @click.stop": ""}, vuePage)
}

func TestHandlerWrittenOverSeveralLines(t *testing.T) {
	variants(t, `@if (selecting) {
<div (click)="
    $event.stopPropagation();
    toggleSelection(entry.uuid)
  ">
  <input type="checkbox" [attr.aria-label]="entry.name" [checked]="chosen" (click)="$event.stopPropagation()" (change)="toggleSelection(entry.uuid)" />
</div>
}`, map[string]string{
		`(change)="toggleSelection(entry.uuid)"`: `(change)="toggleSelection(other.uuid)"`,
		` (click)="$event.stopPropagation()"`:    "",
		` [attr.aria-label]="entry.name"`:        "",
		`<input type="checkbox"`:                 `@if (admin) { <input type="checkbox"`,
	}, angularPage)
}

func TestLayerBehindANativeDialog(t *testing.T) {
	variants(t, `<div class="overlay" id="shade" onclick="callUi('#create')"></div>
<dialog id="create"><h5>Create</h5><button onclick="callUi('#create')">Cancel</button></dialog>`, map[string]string{
		`<button onclick="callUi('#create')">`: `<button onclick="callUi('#edit')">`,
		`</div>`:                               `Open</div>`,
		`<dialog id="create">`:                 `{% if user.admin %}<dialog id="create">`,
		`Cancel</button>`:                      `</button>`,
	}, plainPage)
}

func TestButtonThatFlipsWhatTheClickSets(t *testing.T) {
	variants(t, `function Panel() {
  const [open, setOpen] = useState(false);
  return <section>
    <button onClick={() => setOpen(!open)}>Filters</button>
    {open && <div className="shade" onClick={() => setOpen(false)}>Shade</div>}
  </section>;
}`, map[string]string{
		"{open && <div":            "{<div",
		"setOpen(!open)":           "setOther(!open)",
		"<button onClick":          "<button disabled={busy} onClick",
		"<button onClick={() => s": "<button style={{ display: 'none' }} onClick={() => s",
	}, jsxPage)
}

func TestFunctionThatReadsWhatWasClicked(t *testing.T) {
	variants(t, `function Row({ item }) {
  const open = () => { show(item.id); };
  return <div onClick={open}><span>{item.name}</span><Tooltip><button onClick={() => show(item.id)}>Open</button></Tooltip></div>;
}`, map[string]string{
		"() => { show(item.id); }": "(event) => { show(event.target.id); }",
		"<Tooltip><button onClick={() => show(item.id)}>Open</button></Tooltip>": "<Accordion><button onClick={() => show(item.id)}>Open</button></Accordion>",
	}, jsxPage)
}
