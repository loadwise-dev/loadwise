package frontendfrontend2

import "testing"

func TestEffectRemovesListenerFromDifferentGlobal(t *testing.T) {
	for name, test := range map[string]struct {
		setup, options, cleanup string
		confirm                 bool
	}{
		"wrong global":              {"", "", `document.removeEventListener("click", clicked)`, true},
		"wrong global and function": {"", "", `{ document.removeEventListener("scroll", other); document.removeEventListener("click", other) }`, true},
		"correct global":            {"", "", `window.removeEventListener("click", clicked)`, false},
		"also removes original":     {"", "", `{ document.removeEventListener("click", clicked); window.removeEventListener("click", clicked) }`, false},
		"shadowed target":           {"const document = window;", "", `document.removeEventListener("click", clicked)`, false},
		"aliased handler":           {"const saved = clicked;", "", `document.removeEventListener("click", clicked)`, false},
		"signal":                    {"", ", { signal }", `document.removeEventListener("click", clicked)`, false},
		"once":                      {"", ", { once: true }", `document.removeEventListener("click", clicked)`, false},
		"other event":               {"", "", `document.removeEventListener("keyup", clicked)`, false},
		"opaque cleanup":            {"", "", `{ dispose(); document.removeEventListener("click", clicked) }`, false},
	} {
		source := `import { useEffect } from "react";
declare const signal: AbortSignal, other: () => void, dispose: () => void;
export function Panel() {
  useEffect(() => {
    const clicked = () => other();
    ` + test.setup + `
    window.addEventListener("click", clicked` + test.options + `);
    return () => ` + test.cleanup + `;
  }, []);
  return null;
}`
		if got := findingState(t, "Panel.tsx", source, "react-missing-cleanup"); (got == confirmed) != test.confirm {
			t.Errorf("%s: got %q, want confirmed=%t", name, got, test.confirm)
		}
	}
}
