package main

import (
	"strings"
	"testing"
)

// A missing label depends on the imported stylesheet, so a change to the stylesheet alone must change the result,
// with replay on and with the default caches.
func TestAStylesheetChangeAloneChangesTheResult(t *testing.T) {
	const hidden = ".field {\n  display: none;\n}\n"
	const shown = ".field {\n  color: red;\n}\n"
	for name, extra := range map[string][]string{"replay": nil, "default caches": {"LOADWISE_REPLAY="}} {
		t.Run(name, func(t *testing.T) {
			fixture := newReplayFixture(t)
			fixture.write("src/picker.module.css", shown)
			fixture.write("src/picker.jsx", "import styles from './picker.module.css';\n\n"+
				"export const Picker = () => <input type=\"file\" className={styles.field} />;\n")
			for _, styles := range []string{shown, hidden, shown} {
				fixture.write("src/picker.module.css", styles)
				result := fixture.run(fixture.project, extra, "--only", "a11y", "--all-findings")
				for range storeTries {
					if extra != nil || result.replayed || result.stored() {
						break
					}
					result = fixture.check("--only", "a11y", "--all-findings")
				}
				reported := strings.Contains(result.stdout, "a11y-missing-form-label")
				if reported != (styles == shown) {
					t.Fatalf("stylesheet %q: reported %v\n%s", styles, reported, result.output())
				}
			}
		})
	}
}

// A scoped check reads the working tree and keeps findings on changed lines, so it follows the stylesheet as it is now,
// and a change to the stylesheet alone adds nothing on unchanged component lines.
func TestAStylesheetInAScopedCheck(t *testing.T) {
	const hidden, shown = ".field {\n  display: none;\n}\n", ".field {\n  color: red;\n}\n"
	const picker = "import styles from './picker.module.css';\n\n" +
		"export const Picker = () => <input type=\"file\" className={styles.field} />;\n"
	scopes := [][]string{{"--staged"}, {"--changed-since", "HEAD"}}
	reports := func(fixture *replayFixture, scope []string) bool {
		result := fixture.check(append(scope, "--only", "a11y", "--all-findings")...)
		return strings.Contains(result.stdout, "a11y-missing-form-label")
	}
	added := newReplayFixture(t)
	added.commit()
	added.write("src/picker.module.css", hidden)
	added.write("src/picker.jsx", picker)
	added.git("add", ".")
	for _, styles := range []string{hidden, shown} {
		added.write("src/picker.module.css", styles)
		for _, scope := range scopes {
			if got := reports(added, scope); got != (styles == shown) {
				t.Errorf("%v with stylesheet %q: reported %v", scope, styles, got)
			}
		}
	}
	restyled := newReplayFixture(t)
	restyled.write("src/picker.module.css", hidden)
	restyled.write("src/picker.jsx", picker)
	restyled.commit()
	restyled.write("src/picker.module.css", shown)
	restyled.git("add", ".")
	for _, scope := range scopes {
		if reports(restyled, scope) {
			t.Errorf("%v: a finding on an unchanged line was reported", scope)
		}
	}
}
