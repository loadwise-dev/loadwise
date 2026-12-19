package sharedcore

import "testing"

func TestMatchUnscopedName(t *testing.T) {
	workspaces := []WorkspaceDirectory{{Name: "@org/web"}, {Name: "@other/api"}, {Name: "web"}}
	if got := matchUnscopedName(workspaces, "web"); len(got) != 1 || got[0].Name != "@org/web" {
		t.Errorf("single scoped match: %v", got)
	}
	ambiguous := append(workspaces, WorkspaceDirectory{Name: "@third/web"})
	if got := matchUnscopedName(ambiguous, "web"); len(got) != 0 {
		t.Errorf("ambiguous: %v", got)
	}
}

func TestUnmatchedWorkspaceMessage(t *testing.T) {
	if got := unmatchedWorkspaceMessage("x", []WorkspaceDirectory{}); got != "--workspace x matches no workspace package." {
		t.Errorf("empty: %q", got)
	}
	got := unmatchedWorkspaceMessage("wbe", []WorkspaceDirectory{{Name: "web"}, {Name: "api"}, {Name: "web"}, {Name: ""}})
	want := "--workspace wbe matches no workspace package. Available: api, web. Did you mean \"web\"?"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
	many := []WorkspaceDirectory{}
	for _, name := range []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "b1", "b2", "b3"} {
		many = append(many, WorkspaceDirectory{Name: name})
	}
	got = unmatchedWorkspaceMessage("zzzzzzzz", many)
	want = "--workspace zzzzzzzz matches no workspace package. Available: a1, a2, a3, a4, a5, a6, a7, a8, a9, b1 and 2 more."
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestImplementationSource(t *testing.T) {
	for file, want := range map[string]bool{"a.ts": true, "a.d.ts": false, "a.tsx": true, "a.MJS": true, "a.d.mts": false, "a.json": false, "b.cjs": true} {
		if got := implementationSource.Test(file); got != want {
			t.Errorf("%s: got %v want %v", file, got, want)
		}
	}
}
