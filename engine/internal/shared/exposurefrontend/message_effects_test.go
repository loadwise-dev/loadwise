package exposurefrontend

import "testing"

func TestWidgetStateSetters(t *testing.T) {
	for _, name := range []string{"setIframeHeight", "setIsLoading", "setScrollTop", "setVisible", "setIsOpen", "setDimensions"} {
		if !stateSetter.Test(name) || !layoutState.Test(name) {
			t.Errorf("%s should be a layout state setter", name)
		}
	}
	for _, name := range []string{"setInputValue", "setMessages", "setToken"} {
		if stateSetter.Test(name) && layoutState.Test(name) {
			t.Errorf("%s should not be a layout state setter", name)
		}
	}
	if stateSetter.Test("settle") || stateSetter.Test("resetHeight") {
		t.Error("only `set` followed by an upper-case letter names a state setter")
	}
}
