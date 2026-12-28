package formats

import "testing"

// The number of checkers that ran says nothing about how many of them have findings.
func TestSummaryCountsTheCheckersThatRan(t *testing.T) {
	for _, test := range []struct {
		findings, ran, selected int
		want                    string
	}{
		{3, 3, 4, "3 findings. 3 of 4 selected checkers ran."},
		{1, 1, 1, "1 finding. 1 of 1 selected checkers ran."},
		{0, 0, 5, "0 findings. 0 of 5 selected checkers ran."},
	} {
		if got := summaryLine(test.findings, test.ran, test.selected); got != test.want {
			t.Errorf("%q, want %q", got, test.want)
		}
	}
}
