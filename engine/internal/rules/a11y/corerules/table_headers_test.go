package corerules_test

import "testing"

func TestDataTableWithExplicitRoles(t *testing.T) {
	const page = "/app/index.html"
	const ruleID = "a11y-data-table-missing-headers"
	for _, example := range []struct {
		tableRole, cellRole string
		want                int
	}{
		{"", "", 1},
		{`role="table"`, "", 1},
		{"", `role="cell"`, 1},
		{`role="TABLE"`, `role="cell rowheader"`, 1},
		{`role="presentation"`, "", 0},
		{`role="grid table"`, "", 0},
		{`role="table"`, `role="rowheader cell"`, 0},
		{`role="table"`, `role="columnheader"`, 0},
		{"", `role="presentation"`, 0},
	} {
		source := `<table ` + example.tableRole + `><caption>Orders</caption><tr><td ` + example.cellRole +
			`>Item</td><td>Quantity</td></tr><tr><td>Books</td><td>2</td></tr></table>`
		if got := countFindings(map[string]string{page: source}, page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", source, got, example.want)
		}
	}
}
