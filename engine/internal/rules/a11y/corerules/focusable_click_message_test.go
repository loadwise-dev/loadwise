package corerules_test

import "testing"

// An element with a Tab stop is reached by keyboard, so the message must not say it cannot be.
func TestClickOnFocusableElementIsNotCalledUnreachable(t *testing.T) {
	const rule = "a11y-clickable-non-interactive"
	checkMessage(t, `<div tabindex="0" onclick="open()">Open</div>`, rule, "can take focus, but no key handler")
	checkMessage(t, `<div onclick="open()">Open</div>`, rule, "cannot be reached or activated")
	checkMessage(t, `<div tabindex="-1" onclick="open()">Open</div>`, rule, "cannot be reached or activated")
}
