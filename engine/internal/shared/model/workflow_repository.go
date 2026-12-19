package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// WorkflowRepository is WorkflowRepository of lib/security/files/workflow-repository.ts: what the GitHub Actions
// checks know about the file's repository.
type WorkflowRepository struct {
	// RunsWorkflows is false for a workflow file outside the repository root's .github/workflows, which GitHub never
	// runs.
	RunsWorkflows bool
	// LockedRefs holds the `owner/action@ref` entries a `gh actions-lock` file maps to a commit.
	LockedRefs *jskit.Set[string]
	// Owner is the lower-case owner of the github.com `origin` remote; "" when unknown.
	Owner string
}
