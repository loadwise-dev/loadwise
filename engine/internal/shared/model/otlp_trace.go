// Port of lib/performance/types/otlp-trace.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// OtlpRecord is a JSON object as read from an OTLP export, before any member is validated.
type OtlpRecord = *jskit.Map[string, any]

// OtlpSpan is a span once its numeric kind and status code were validated; the other members stay as exported
// (unvalidated JSON values, nil when absent).
type OtlpSpan struct {
	OtlpObservedSpan
	TraceID      any
	SpanID       any
	ParentSpanID any
	Name         any
	Kind         *int
	Attributes   any
}

// RepeatedSpanGroup is sibling database spans that share one operation signature under one parent.
type RepeatedSpanGroup struct {
	DuplicateReadGroup
	RuleID        string
	ExampleSpanID string
	// BatchParent is nil for `null`.
	BatchParent   *string
	SignatureKind string
	ReadCommand   string
	// Timing is a SpanTiming of lib/performance/evidence/span-timing.ts, which the outside-program-jobs evidence unit
	// owns.
	Timing any // TODO(R-perf-evidence-frontend-seo): SpanTiming
}

// TraceState is what one inspection accumulates while it walks the export.
type TraceState struct {
	Seen       *jskit.Set[string]
	Groups     *jskit.Map[string, *RepeatedSpanGroup]
	Signatures *jskit.Map[string, string]
	// BatchParents are the parent span ids of batch spans.
	BatchParents *jskit.Set[string]
	// DuplicateReads is a DuplicateReads of lib/performance/evidence/cache-reads.ts.
	DuplicateReads any // TODO(R-perf-datastores-evidence): DuplicateReads
	// NonDatabaseKeys are the attribute keys of the last span that had no database attributes, to skip re-validating the
	// layout.
	NonDatabaseKeys []string
	LastTraceID     string
	LastParentID    string
}
