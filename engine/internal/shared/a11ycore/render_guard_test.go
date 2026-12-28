package a11ycore

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestButtonRenderExcludesReturn(t *testing.T) {
	const source = `
function Picker() {
  const [item] = useState(null);
  const available = check();
  let enabled = check();
  const save = async (event: any) => { if (!item) return false; event.preventDefault(); await write() };
  const late = async event => { if (!item) return; await write(); event.preventDefault() };
  const mutable = event => { if (!enabled) return; event.preventDefault() };
  const shadow = event => { const item = false; if (!item) return; event.preventDefault() };
  const skipped = event => { if (item) return; event.preventDefault(); write() };
  const property = event => { if (!item.valid) return; event.preventDefault() };
  const plain = event => { if (!item) return; write() };
  return <form>
    {!item ? <><button id="opposite" onClick={save}/><button id="empty" onClick={skipped}/></> : (
      <>
        <button id="selected" onClick={save}/>
        <button id="late" onClick={late}/>
        <button id="shadow" onClick={shadow}/>
        <button id="plain" onClick={plain}/>
      </>
    )}
    {available ? <button id="inline" onClick={e => { if (!available) return; e.preventDefault(); write() }}/> : null}
    {enabled ? <button id="mutable" onClick={mutable}/> : null}
    {item.valid ? <button id="property" onClick={property}/> : null}
    <button id="unconditional" onClick={save}/>
  </form>
}
`
	document := clickDocument(t, "/repo/view.tsx", source)
	count := 0
	for _, element := range template.WalkElements(document.Roots) {
		if element.TagName != "button" {
			continue
		}
		count++
		id, _ := template.StaticAttributeText(element, "id")
		want := id == "selected" || id == "inline" || id == "empty"
		click := template.AttributeNamed(element, "onclick")
		if click == nil || click.PreventsDefault != want {
			t.Errorf("%s: want cancellation %t, got %+v", id, want, click)
		}
	}
	if count != 10 {
		t.Fatalf("got %d buttons", count)
	}
}
