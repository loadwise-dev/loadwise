package coreautofocus_test

import "testing"

func TestInnerButtonDisabledOnlyWhileTheClickReturnsEarly(t *testing.T) {
	variants(t, `function Row({ album }) {
  return <tr onClick={(event) => { if (editing()) return; if (event.target.closest("button, label")) return; selectAlbum(album); }}><td><Button disabled={editing()} onClick={() => selectAlbum(album)}>{album.name}</Button></td></tr>
}`, map[string]string{
		"disabled={editing()}":         "disabled={saving()}",
		"() => selectAlbum(album)}":    "() => editAlbum(album)}",
		"if (editing()) return;":       "if (editing()) { flush(); return; }",
		"<Button disabled={editing()}": "<Button tabIndex={-1}",
	}, jsxPage)
}

func TestInnerButtonHandsOnItsOwnEvent(t *testing.T) {
	variants(t, `function Bar({ onCollapse }) {
  return <div onClick={(e) => { e.stopPropagation(); onCollapse(e) }}><button title="Collapse" onClick={(e) => { e.stopPropagation(); e.currentTarget.blur(); onCollapse(e) }}><Icon /></button><b>x</b></div>
}`, map[string]string{
		"blur(); onCollapse(e) }": "blur(); onCollapse(e.target) }",
		"e.currentTarget.blur();": "onPin();",
		"<button title":           "{ready && <button title",
	}, jsxPage)
}

func TestTernaryHandlerNeedsNoMatchingConditionOnAnAlwaysUsableButton(t *testing.T) {
	variants(t, `function Divider({ item, editing }) {
  return <div onClick={!editing ? () => patch(item.id, { folded: !item.folded }) : undefined}><button aria-label="Fold" onClick={(e) => { e.stopPropagation(); patch(item.id, { folded: !item.folded }) }}><i /></button><b>x</b></div>
}`, map[string]string{
		`aria-label="Fold" `: `aria-label="Fold" disabled={saving} `,
	}, jsxPage)
}

func TestButtonUnderTheConditionTheClickAsksFor(t *testing.T) {
	variants(t, `function Views({ views }) {
  return <li onClick={() => { if (views.length > 0) setOpen((open) => !open); }}><span>Views</span>{views.length > 0 && (<button aria-label="Expand" onClick={(e) => { e.stopPropagation(); setOpen((open) => !open); }}><i /></button>)}</li>
}`, map[string]string{
		"{views.length > 0 && (": "{wide && (",
		"if (views.length > 0) ": "",
	}, jsxPage)
}

func TestComputedAriaDisabledDoesNotStopTheInnerButton(t *testing.T) {
	variants(t, `function Trigger({ disabled }) {
  return <div onClick={handleToggle}><button aria-label="Open" aria-disabled={disabled || undefined} onClick={(e) => { e.stopPropagation(); handleToggle(); }}><i /></button></div>
}`, map[string]string{
		"aria-disabled={disabled || undefined}": `aria-disabled="true"`,
	}, jsxPage)
}

func TestEscapeRepeatsTheDialogBackdrop(t *testing.T) {
	variants(t, `function Panel() {
  const keydown = (e) => { if (isHotkey('esc', e)) { close() } }
  return <div className="fixed inset-0" onClick={() => close()}><div onClick={(e) => e.stopPropagation()}><input /></div></div>
}`, map[string]string{
		"{ close() } }":                  "{ submit() } }",
		"'esc'":                          "'enter'",
		"onClick={() => close()}":        "onClick={() => save()}",
		"(e) => e.stopPropagation()}><i": "(e) => select(e)}><i",
	}, jsxPage)
}

func TestAnchorHandlerWrittenAsAClassField(t *testing.T) {
	variants(t, `class Panel {
  private onWarning = (event) => {
    if (event.target instanceof HTMLAnchorElement) { this.report(); }
  };
  render() { return <div dangerouslySetInnerHTML={{ __html: text }} onClick={this.onWarning}></div> }
}`, map[string]string{
		"instanceof HTMLAnchorElement": "instanceof HTMLElement",
		"if (event.target":             "this.track();\n    if (event.target",
	}, jsxPage)
}

func TestInnerButtonMustActWhereAndWhenTheRowDoes(t *testing.T) {
	variants(t, `function Row({ album }) {
  const pick = (event) => {
    store.select(album)
  }
  return <tr onClick={(e) => { if (locked) return; pick(e); log() }}><td><button className="name" onClick={(e) => { e.currentTarget.blur(); pick(e); log() }}>Open</button></td></tr>
}`, map[string]string{
		"store.select(album)":                "store.select(event.currentTarget.dataset.id)",
		`className="name"`:                   `className="name md:hidden"`,
		"if (locked) return; pick(e); log()": "pick(e); if (locked) return; log()",
	}, jsxPage)
}

func TestEscapeMustCloseTheSameDialog(t *testing.T) {
	variants(t, `function Menu() {
  return <input onKeyDown={(e) => { if (e.key === 'Enter') { close() } }} />
}
function Dialog({ close }) {
  const onKey = (e) => { if (e.key === 'Escape') close() }
  return <div className="cover" onClick={() => close()}><div onClick={(e) => e.stopPropagation()}><p>x</p></div></div>
}`, map[string]string{
		"=== 'Escape'":           "!== 'Escape'",
		"if (e.key === 'Escape'": "if (!isHotkey('Escape', e)",
		"const onKey = (e) => { if (e.key === 'Escape') close() }":                                                                "// if (e.key === 'Escape') close()",
		"'Enter') { close() } }} />\n}\nfunction Dialog({ close }) {\n  const onKey = (e) => { if (e.key === 'Escape') close() }": "'Escape') { close() } }} />\n}\nfunction Dialog({ close }) {",
	}, jsxPage)
	variants(t, `class Prompt {
  onKey = (e) => { switch (e.key) { case 'Escape': this.cancel(); break } }
  render() { return <div onClick={this.cancel}><div onClick={(e) => e.stopPropagation()}><input onKeyDown={this.onKey} /></div></div> }
}`, map[string]string{"case 'Escape'": "case 'Enter'"}, jsxPage)
}

func TestEscapeDoesNotStandForAToggle(t *testing.T) {
	assertClickContext(t, jsxPage(`function Row({ item }) {
  const onKey = (e) => { if (e.key === 'Escape') toggle(item) }
  return <li onClick={() => toggle(item)}><b onClick={(e) => e.stopPropagation()}>x</b></li>
}`), false)
}

func TestInjectedHtmlHandlerThatSkipsAnchorsStaysVisible(t *testing.T) {
	variants(t, `class Panel {
  private onText = (event) => {
    if (event.target.closest('a')) { this.report(); }
  };
  render() { return <div dangerouslySetInnerHTML={{ __html: text }} onClick={this.onText}></div> }
}`, map[string]string{
		"closest('a')":              "closest('a') === null",
		"event.target.closest('a')": "event.target instanceof HTMLAnchorElement === false",
	}, jsxPage)
}
