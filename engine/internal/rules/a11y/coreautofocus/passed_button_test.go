package coreautofocus_test

import "testing"

func TestWrapperAroundAComponentThatIsAPlainButton(t *testing.T) {
	variants(t, `function Key({ label, ...position }) {
  return <button type="button" style={position}>{label}</button>
}
function Board({ keys, onKey }) {
  return <div onClick={() => onKey(keys)}><Key {...keys} /></div>
}`, map[string]string{
		`<button type="button"`: `<button type="button" disabled={position.off}`,
		"style={position}":      "{...position}",
		"<button type=\"button\" style={position}>{label}</button>": "<span style={position}>{label}</span>",
		"return <button": "if (!label) return null; return <button",
	}, jsxPage)
}
