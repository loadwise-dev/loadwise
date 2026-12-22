package lwconfig

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCommandLinesThatAreAChecksRunAsOne(t *testing.T) {
	cwd := t.TempDir()
	if err := os.Mkdir(filepath.Join(cwd, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	getenv := func(string) string { return "" }
	for _, testCase := range []struct{ argv, want []string }{
		{nil, []string{"check"}},
		{[]string{"app", "--json"}, []string{"check", "app", "--json"}},
		{[]string{"--all-findings"}, []string{"check", "--all-findings"}},
		{[]string{"--report-crashes", "check", "app"}, []string{"check", "--report-crashes", "app"}},
		{[]string{"--concurrency", "2", "check"}, []string{"check", "--concurrency", "2"}},
	} {
		got, err := CheckArguments(testCase.argv, cwd, getenv)
		if err != nil || !slices.Equal(got, testCase.want) {
			t.Errorf("%q: got %q %v, want %q", testCase.argv, got, err, testCase.want)
		}
	}
	if _, err := CheckArguments([]string{"chek"}, cwd, getenv); err == nil || !strings.Contains(err.Error(), `"check" command`) {
		t.Errorf("a misspelled command: %v", err)
	}
}
