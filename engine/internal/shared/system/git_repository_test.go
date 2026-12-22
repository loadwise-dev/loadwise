package system

import (
	"errors"
	"testing"
)

func TestRepositoryFailureRepeatsGitUnlessThereIsNoRepository(t *testing.T) {
	refused, crashed := 128, 3
	for _, test := range []struct {
		name   string
		result GitResult
		want   string
	}{
		{"no repository", GitResult{Status: &refused, Stderr: "fatal: not a git repository (or any of the parent directories): .git\n"}, ""},
		{"no git", GitResult{Error: errors.New("spawn git ENOENT"), NotFound: true}, ""},
		{"another owner", GitResult{Status: &refused, Stderr: "fatal: detected dubious ownership in repository at '/work'\n"},
			"fatal: detected dubious ownership in repository at '/work'"},
		{"cannot start", GitResult{Error: errors.New("resource temporarily unavailable")}, "resource temporarily unavailable"},
		{"silent failure", GitResult{Status: &crashed}, "git stopped with exit code 3"},
	} {
		if got := repositoryFailure(test.result); got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}
