package sitefix

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// NewFix is the FindingFix object a builder's result becomes, keys in the JavaScript order: changes, then note,
// requiresReview, requiresExplicitSelection, sourceSnapshot and comment when set. Call ApplySafetyTier after
// remembering its comment rows.
func NewFix(changes []Change, result *Result) *jsv.Object {
	objects := make([]any, len(changes))
	for index, change := range changes {
		objects[index] = change.Object()
	}
	fix := jsv.NewObject(jsv.Member{Key: "changes", Value: objects})
	if result.Note != "" {
		fix.Set("note", result.Note)
	}
	if result.RequiresReview || result.RequiresExplicitSelection {
		fix.Set("requiresReview", true)
	}
	if result.RequiresExplicitSelection {
		fix.Set("requiresExplicitSelection", true)
	}
	if result.SourceSnapshot != nil {
		fix.Set("sourceSnapshot", result.SourceSnapshot)
	}
	if result.Comment != "" {
		fix.Set("comment", result.Comment)
	}
	return fix
}

// ApplySafetyTier is fix-safety-tiers applySafetyTier: stamps `safety` on the fix in place. A fix is unsafe when its
// rule is classified as behaviour-changing or the builder asked for review.
func ApplySafetyTier(ruleID string, fix *jsv.Object) {
	classified, isClassified := tables().UnsafeFixReasons[ruleID]
	if !(jsv.Truthy(fix.Get("requiresReview")) || jsv.Truthy(fix.Get("requiresExplicitSelection")) || isClassified) {
		fix.Set("safety", "safe")
		return
	}
	fix.Set("requiresReview", true)
	fix.Set("safety", "unsafe")
	if isClassified && !jsv.Truthy(fix.Get("safetyReason")) {
		fix.Set("safetyReason", classified)
	}
}

// UnsafeFixReason is the safety tier's reason for a rule classified as behaviour-changing.
func UnsafeFixReason(ruleID string) (string, bool) {
	reason, ok := tables().UnsafeFixReasons[ruleID]
	return reason, ok
}
