package nodeargs

import (
	"slices"
	"testing"
)

var testOptions = []Option{{Name: "help", Short: "h", Boolean: true}, {Name: "project", Short: "p"}}

func TestParseReadsOptionsAndPositionals(t *testing.T) {
	values, err := Parse([]string{"a", "-hpvalue", "--project=last", "--", "--help"}, testOptions)
	if err != nil {
		t.Fatal(err)
	}
	if !values.Bool("help") || !slices.Equal(values.All("project"), []string{"value", "last"}) ||
		!slices.Equal(values.Positionals, []string{"a", "--help"}) {
		t.Errorf("%+v", values)
	}
}

func TestParseWordsShortOptionErrorsAsNodeDoes(t *testing.T) {
	_, err := Parse([]string{"-p"}, testOptions)
	if err == nil || err.Error() != "Option '-p, --project <value>' argument missing" {
		t.Errorf("%v", err)
	}
}

func TestGlobalOptionsTakesConcurrencyAndRenamesAllFindings(t *testing.T) {
	getenv := func(string) string { return "" }
	kept, err := GlobalOptions([]string{"--concurrency", "2", "--all-findings", "--", "--all-findings"}, getenv)
	if err != nil || !slices.Equal(kept, []string{"--include-contextual", "--", "--all-findings"}) {
		t.Errorf("%v %v", kept, err)
	}
}
