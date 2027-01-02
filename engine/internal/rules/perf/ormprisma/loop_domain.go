// What a per-item loop walks, in the terms the loop rules report: a small fixed set (the finding
// moves to review), a proven N+1 source such as database rows or request input (the finding is
// confirmed), or anything else (left as it was). Sentry's N+1 detector likewise needs a source
// query whose result feeds the loop; unknown domains keep their default so recall does not drop.
package ormprisma

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// loopDomainKind is the `kind` union of LoopDomain.
type loopDomainKind string

const (
	loopDomainBounded loopDomainKind = "bounded"
	loopDomainSource  loopDomainKind = "source"
	loopDomainOther   loopDomainKind = "other"
)

// LoopDomain is what a per-item loop walks: bounded (with Reason), a proven source (with Provenance) or other.
type LoopDomain struct {
	Kind       loopDomainKind
	Reason     string
	Provenance collectionanalysis.CollectionProvenance
}

// LoopDomainLoopDomain is loopDomain (renamed: the type took the name).
func LoopDomainLoopDomain(node *ast.Node, context *rule.Context) LoopDomain {
	trace := loopDomainTrace(node, context)
	provenance := finish(trace)
	if provenance.Size == "bounded" {
		return LoopDomain{Kind: loopDomainBounded, Reason: collectionanalysis.BOUNDED_COLLECTION_REASON}
	}
	if provenance.Size == "large" && (provenance.Source == "database" || provenance.Source == "request") {
		return LoopDomain{Kind: loopDomainSource, Provenance: provenance}
	}
	if provenance.Size == "unknown" && trace.ReviewPageSize {
		return LoopDomain{Kind: loopDomainOther, Reason: provenance.Reason}
	}
	return LoopDomain{Kind: loopDomainOther}
}

func sourceConfidenceReason(provenance collectionanalysis.CollectionProvenance) string {
	if provenance.Source == "database" {
		return "The loop walks rows from a database query (" + provenance.Reason + "), so the repeated work grows with stored data."
	}
	return "The loop walks request input (" + provenance.Reason + "), so the caller controls how often the work repeats."
}

// ConfirmedSourceDetails is confirmedSourceDetails: report details for a finding whose loop walks a proven source;
// nil for every other domain.
func ConfirmedSourceDetails(domain LoopDomain) *model.ReportDetails {
	if domain.Kind != loopDomainSource {
		return nil
	}
	return &model.ReportDetails{Extra: rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", sourceConfidenceReason(domain.Provenance))}
}

// BoundedDomainReason is boundedDomainReason: the reason of a bounded domain, ok false otherwise.
func BoundedDomainReason(domain LoopDomain) (string, bool) {
	if domain.Kind != loopDomainBounded {
		return "", false
	}
	return domain.Reason, true
}
