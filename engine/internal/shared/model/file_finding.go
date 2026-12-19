// Port of lib/security/types/file-finding.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/rule"

// FindingConfidence is the `confidence` member of a finding.
type FindingConfidence string

const (
	FindingConfidenceConfirmed FindingConfidence = "confirmed"
	FindingConfidenceLikely    FindingConfidence = "likely"
	FindingConfidencePossible  FindingConfidence = "possible"
)

// FileFindingBody is what a project-file check knows about one finding before its rule id is attached.
type FileFindingBody struct {
	Line int
	// Column is nil when undefined.
	Column           *int
	Message          string
	ContextualReason string
	// Confidence is "" when undefined.
	Confidence       FindingConfidence
	ConfidenceReason string
}

// FileFinding is a finding of a project-file check (env, Dockerfile, compose): always positioned by line.
type FileFinding = *rule.Finding
