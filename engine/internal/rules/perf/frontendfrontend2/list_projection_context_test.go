package frontendfrontend2

import "testing"

// A returned call changes how the static-list check treats untyped iteration.
// An ordinary call must still count even after filtering Vue candidates.
func TestListProjectionContextWithUntypedIteration(t *testing.T) {
	const setup = `declare const items: any;
		const rows = ["first"];
		items.map(value => rows.push(value));
	`
	for _, sample := range []struct {
		body string
		want bool
	}{
		{`if (!row) return null; return <Row key={i} />;`, true},
		{`if (!row) return String(i); return <Row key={i} />;`, false},
		{`const nested = () => { return String(i); }; return <Row key={i} />;`, true},
		{`if (!row) return <>{String(i)}</>; return <Row key={i} />;`, true},
	} {
		source := setup + "rows.map((row, i) => { " + sample.body + " });"
		if found := findingState(t, "Rows.tsx", source, "react-index-as-key") != noFinding; found != sample.want {
			t.Errorf("%s: finding = %t, want %t", sample.body, found, sample.want)
		}
	}
}
