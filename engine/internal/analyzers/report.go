package analyzers

import "github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"

// Single-unit builds can omit the request rules. The registry links their full implementations when present.
var (
	RelativeToProject     = reportcontext.RelativeToProject
	IsTestSourceIn        = reportcontext.IsTestSourceIn
	ReviewedReason        = reportcontext.ReviewedReason
	RepeatedReviewContext = reportcontext.RepeatedReviewContext
	HotPathOf             = reportcontext.HotPathOf
)
