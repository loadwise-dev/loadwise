package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// stillReported checks clicks for which no control in the source stands.
func stillReported(t *testing.T, sources map[string]string, document func(string) *template.MarkupDocument) {
	t.Helper()
	for name, source := range sources {
		t.Run(name, func(t *testing.T) { assertClickContext(t, document(source), false) })
	}
}

func TestButtonOutOfReachOrWithoutName(t *testing.T) {
	variants(t, `const Row = ({ item, ready, on }) => <div>
  <p onClick={() => { if (ready) pick(item); }}>{item.name}</p>
  {ready && <button onClick={() => pick(item)}>Pick</button>}
</div>;`, map[string]string{
		"<button ":       "<button tabIndex={-1} ",
		"<button":        "<button tabIndex={on ? 0 : -1}",
		"<button o":      "<button className={on ? 'block' : 'hidden'} o",
		"<button on":     "<button className={cn('px-2', !on && 'hidden')} on",
		">Pick</button>": "><Star /></button>",
		"Pick</button>":  "{on ? <Spinner /> : <Star />}</button>",
		"<button onClick={() => pick(item)}>Pick</button>":            `<button label="Pick" onClick={() => pick(item)}><Star /></button>`,
		"{ready && <button onClick={() => pick(item)}>Pick</button>}": "<MenuContent>{ready && <Button onClick={() => pick(item)}>Pick</Button>}</MenuContent>",
		"ready && <button onClick={() => pick(item)}>Pick</button>":   "ready && <button onClick={() => { if (on) return; pick(item); }}>Pick</button>",
		"onClick={() => pick(item)}":                                  "onClick={() => { if (getSelection().toString() || !on) return; pick(item); }}",
	}, jsxPage)
}

func TestOtherNamesBehindTheSameText(t *testing.T) {
	stillReported(t, map[string]string{
		"row of a list component": `const Page = ({ rows, row, ready }) => <main>
  <List items={rows} renderItem={(row) => <div onClick={() => { if (ready) pick(row); }}>{row.name}</div>} />
  {ready && <button onClick={() => pick(row)}>Pick</button>}
</main>;`,
		"spread of the row": `const Page = ({ rows, row, ready }) => <main>
  {rows.map((row) => <div onClick={() => { if (ready) pick({ ...row }); }}>{row.name}</div>)}
  {ready && <button onClick={() => pick({ ...row })}>Pick</button>}
</main>;`,
		"second parameter": `function Row({ id }) {
  const choose = (event, id) => { pick(id); };
  return <div><p onClick={choose}>A</p><button onClick={() => pick(id)}>Pick</button></div>;
}`,
		"function outside the loop": `function Rows({ rows, item }) {
  const choose = () => { pick(item); };
  return rows.map((item) => <div><p onClick={choose}>A</p><button onClick={() => pick(item)}>Pick</button></div>);
}`,
		"spaces inside a text": `const Row = () => <div><p onClick={() => pick('a b')}>A</p><button onClick={() => pick('ab')}>Pick</button></div>;`,
	}, jsxPage)
}

func TestPageHandlerThatIsHandedItsElement(t *testing.T) {
	stillReported(t, map[string]string{
		"element":      `<div class="overlay" onclick="callUi(this)"></div><dialog><button onclick="callUi(this)">Cancel</button></dialog>`,
		"its data":     `<div class="overlay" data-id="1" onclick="callUi(this.dataset.id)"></div><dialog><button data-id="2" onclick="callUi(this.dataset.id)">Cancel</button></dialog>`,
		"event":        `<div class="overlay" onclick="callUi(event)"></div><dialog><button onclick="callUi(event)">Cancel</button></dialog>`,
		"event target": `<div class="overlay" id="a" onclick="callUi(event.target.id)"></div><dialog><button id="b" onclick="callUi(event.target.id)">Cancel</button></dialog>`,
	}, plainPage)
	// In a component template these are names of the component.
	assertClickContext(t, angularPage(`<ul><li *ngFor="let event of events" (click)="ready && this.open(event)">
  <button *ngIf="ready" (click)="$event.stopPropagation(); this.open(event)">Open</button>
</li></ul>`), true)
}

func TestTemplateThatReadsTheStateAgain(t *testing.T) {
	variants(t, `<template><li @click="setOpen(!open)"><button aria-label="Open" @click.stop="setOpen(!open)"><i /></button></li></template>`,
		map[string]string{"@click.stop": "@click"}, vuePage)
}

func TestPropThatShowsTheButtonByDefault(t *testing.T) {
	stillReported(t, map[string]string{
		"an owner can turn it off": `<template><div>
  <p @click="openModal"><img alt="" /></p>
  <button v-if="showBtn" @click="openModal">Choose</button>
</div></template>
<script>export default { props: { showBtn: { type: Boolean, default: true } } }</script>`,
	}, vuePage)
}

func TestStoppedChangeLeavesTheClick(t *testing.T) {
	variants(t, `<template><li @click="ready && emit('toggle', row.id)">
  <OCheckbox v-if="ready" :model-value="shown" :aria-label="row.name" @click.stop @change="$event.stopPropagation(); emit('toggle', row.id)" />
</li></template>`, map[string]string{"@click.stop ": ""}, vuePage)
}

func TestButtonInTheBubbleOfATooltip(t *testing.T) {
	variants(t, `<template><div><p @click="ready && pick(1)">One</p>
  <a-tooltip><template #default><button v-if="ready" @click="pick(1)">Pick</button></template></a-tooltip>
</div></template>`, map[string]string{"#default": "#title"}, vuePage)
}
