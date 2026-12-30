package frontend

import "testing"

func TestPassiveListenerEventForwarding(t *testing.T) {
	for _, example := range []struct {
		handler string
		offer   bool
	}{
		{`event => cancel(event)`, false},
		{`(event, ignored = cancel(event)) => update()`, false},
		{`(event, {ignore = cancel(event)} = {}) => update()`, false},
		{`function(event, ignored = cancel(arguments[0])) { update() }`, false},
		{`event => update(event.deltaY)`, true},
		{`(event, offset = event.deltaY) => update(offset)`, true},
		{`(event, step = 10) => update(event.deltaY * step)`, true},
	} {
		text := `panel.addEventListener("wheel", ` + example.handler + `);`
		got := passiveListenerFix(frontendCallInput(t, text, "addEventListener"))
		if (got != nil) != example.offer {
			t.Errorf("%s: offered = %t, want %t", example.handler, got != nil, example.offer)
		}
	}
}
