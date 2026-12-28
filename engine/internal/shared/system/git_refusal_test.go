package system

import "testing"

func TestRepositoryRefusalSaysWhatToDo(t *testing.T) {
	const repair = ". Run `git status` in it, fix what Git reports, then run Loadwise again."
	for _, test := range []struct{ name, detail, want string }{
		{"another owner", "fatal: detected dubious ownership in repository at '/my work'\nTo add an exception for this directory, call:\n\n" +
			"\tgit config --global --add safe.directory '/my work'\n",
			"Git refuses to read this repository because another user owns it. If you trust it, run `git config --global --add " +
				"safe.directory '/my work'`, then run Loadwise again."},
		{"damaged index", "error: bad signature 0x67617262\r\nfatal: index file corrupt\r\n",
			"Git cannot read this repository: bad signature 0x67617262" + repair},
		{"closed index", "fatal: .git/index: index file open failed: Permission denied\n",
			"Git cannot read this repository: .git/index: index file open failed: Permission denied" + repair},
		{"broken settings", "fatal: bad config line 8 in file .git/config", "Git cannot read this repository: bad config line 8 in file .git/config" + repair},
		{"no repository", "fatal: not a git repository (or any of the parent directories): .git", ""},
		{"missing commit", "fatal: Not a valid object name nope", ""},
		{"wrong use of Git", "error: unknown option `nope'\nusage: git diff", ""},
		{"only a warning", "warning: unable to access '/root/.config/git/ignore': Permission denied\nfatal: Not a valid object name nope", ""},
	} {
		got := ""
		if refusal := RepositoryRefusal(test.detail); refusal != nil {
			got = refusal.Error()
		}
		if got != test.want {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}

// A command that worked may still warn, and Loadwise's own wrong use of Git ends with another status.
func TestOnlyAFatalAnswerIsARefusal(t *testing.T) {
	for status, isRefusal := range map[int]bool{0: false, 1: false, gitFatalStatus: true, gitUsageStatus: false} {
		result := refused(GitResult{Status: &status, Stderr: "fatal: index file corrupt"})
		if (result.Error != nil) != isRefusal {
			t.Errorf("status %d: %+v", status, result)
		}
	}
}
