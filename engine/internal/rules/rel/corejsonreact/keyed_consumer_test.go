package corejsonreact

import (
	"slices"
	"testing"
)

func TestListKeysForFilteredProp(t *testing.T) {
	const start = `import Grid from "./grid";
export function View(rows:any) {
  const cells = rows?.map(row => {
    if (row.hide) return null;
    if (row.select) return <Select />;
    return <Link />;
  })`
	const pass = `; return <Grid cells={cells} />; }`
	const keyed = `export default ({cells = []}:any) => (
  <ul data-count={cells.length}>{cells.map((cell, index) => <li key={index}>{cell}</li>)}</ul>
);`
	const filtered = start + ".filter(Boolean)" + pass
	for _, example := range []struct {
		name, source, grid string
		contextual         bool
	}{
		{"keyed", filtered, keyed, true},
		{"unfiltered", start + pass, keyed, true},
		{"raw list", filtered, `export default ({cells}:any) => <ul>{cells}</ul>`, false},
		{"mixed use", filtered, `export default ({cells}:any) => <>{cells.map((cell,i) => <li key={i}>{cell}</li>)}{cells}</>`, false},
		{"missing wrapper key", filtered, `export default ({cells}:any) => <ul>{cells.map(cell => <li>{cell}</li>)}</ul>`, false},
		{"escaping filter", start + ".filter((item,index,items) => publish(items))" + pass, keyed, false},
		{"shadowed Boolean", "const Boolean = publish; " + filtered, keyed, false},
		{"also rendered directly", start + `.filter(Boolean); return <><Grid cells={cells} />{cells}</>; }`, keyed, false},
	} {
		flags := listKeyContextFlags(t, example.source, example.grid)
		if !slices.Equal(flags, []bool{example.contextual, example.contextual}) {
			t.Errorf("%s: got contextual flags %v, want both %v", example.name, flags, example.contextual)
		}
	}
}
