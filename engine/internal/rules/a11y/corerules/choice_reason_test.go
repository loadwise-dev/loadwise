package corerules_test

import (
	"strings"
	"testing"
	"time"
)

func TestChoiceThatCannotStandInForTheRow(t *testing.T) {
	const rule = "a11y-clickable-non-interactive"
	const react, vue = "/p/src/Picker.tsx", "/p/src/Row.vue"
	picker := func(name, box string, contextual bool) projectExample {
		source := "function RowCheckbox({ selected, onToggle }) {\n  return " + box + ";\n}\n" +
			"export function Picker({ selected, toggle }) {\n  return <div onClick={() => toggle(1)}><RowCheckbox selected={selected} /><span>Ann</span></div>;\n}"
		return projectExample{name, react, rule, map[string]string{react: source, "/p/package.json": "{}"}, contextual}
	}
	row := func(name, inside string, contextual bool) projectExample {
		source := "<template><div @click=\"store.select(field)\">" + inside + "<span>{{ field.label }}</span></div></template>"
		return projectExample{name, vue, rule, map[string]string{vue: source, "/p/package.json": "{}"}, contextual}
	}
	checkProjects(t, []projectExample{
		picker("box that only draws the state", `<div className="box">{selected && <Check />}</div>`, false),
		picker("box around a real input", `<input type="checkbox" checked={selected} />`, true),
		row("toggle of another setting", `<label @click.stop><input type="checkbox" @change="toggle('reqd', $event)" /></label>`, false),
		row("same selection behind a stopped click", `<span @click.stop><input type="checkbox" @change="store.select(field)" /></span>`, true),
		row("choice the click reaches", `<input type="checkbox" :checked="selected" />`, true),
	})
}

func TestManyRowsWithTheSameChoiceStayFast(t *testing.T) {
	const page = "/p/src/Rows.tsx"
	rows := strings.Repeat("    <div onClick={() => toggle(1)}><span onClick={(event) => event.stopPropagation()}><b>x</b></span><RowCheckbox selected={selected} /></div>\n", 5000)
	source := "function RowCheckbox({ selected }) {\n  return <div>{selected && <Check />}</div>;\n}\nexport function Rows({ selected, toggle }) {\n  return <section>\n" + rows + "  </section>;\n}"
	started := time.Now()
	if count := countFindings(map[string]string{page: source}, page, "a11y-clickable-non-interactive"); count != 5000 {
		t.Errorf("%d findings", count)
	}
	if elapsed := time.Since(started); elapsed > 20*time.Second {
		t.Errorf("5000 rows took %s", elapsed)
	}
}
