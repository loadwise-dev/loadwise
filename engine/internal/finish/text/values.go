// Package text prints the text and JSON reports of `loadwise check` and its checkers, byte for byte like the
// JavaScript CLI: the source pillars (performance, reliability, accessibility), security, maintainability, and the
// parent report that combines the checkers' outputs.
//
// Every function returns what JavaScript writes to stdout (and, for the parent report, stderr) as one string, built
// in a strings.Builder instead of one write per line. Inputs are the finished report objects plus explicit option
// structs; nothing here reads the environment, the file system or git.
package text

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reviewcomment"
)

// jsString is String(value), as a template literal interpolates it.
func jsString(value jsv.Value) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case string:
		return typed
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case float64:
		return jskit.NumberToString(typed)
	case int:
		return jskit.NumberToString(float64(typed))
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			parts[index] = joinItem(item)
		}
		return strings.Join(parts, ",")
	case *jsv.Object:
		return "[object Object]"
	}
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return ""
}

// joinItem is how Array.prototype.join writes one item: null and undefined become empty.
func joinItem(value jsv.Value) string {
	if jsv.Nullish(value) {
		return ""
	}
	return jsString(value)
}

// joinValues is values.join(separator).
func joinValues(values []jsv.Value, separator string) string {
	parts := make([]string, len(values))
	for index, value := range values {
		parts[index] = joinItem(value)
	}
	return strings.Join(parts, separator)
}

// objectOf returns value as an object, or nil.
func objectOf(value jsv.Value) *jsv.Object {
	object, _ := value.(*jsv.Object)
	return object
}

// field is object?.[key]: Undefined for a missing object.
func field(object *jsv.Object, key string) jsv.Value {
	if object == nil {
		return jsv.Undefined
	}
	return object.Get(key)
}

func truthy(object *jsv.Object, key string) bool { return jsv.Truthy(field(object, key)) }

// findingsOf returns report.findings as objects; a non-object item stays nil and prints like an empty finding.
func findingsOf(report *jsv.Object) []*jsv.Object {
	items, _ := field(report, "findings").([]any)
	findings := make([]*jsv.Object, len(items))
	for index, item := range items {
		findings[index] = objectOf(item)
		if findings[index] == nil {
			findings[index] = jsv.NewObject()
		}
	}
	return findings
}

// warningNote is settings.warningNote(findings): findings at level "warn" do not affect the exit code.
func warningNote(findings []*jsv.Object) string {
	count := 0
	for _, finding := range findings {
		if finding.Get("level") == "warn" {
			count++
		}
	}
	if count == 0 {
		return ""
	}
	return jskit.NumberToString(float64(count)) + " finding(s) are warnings and do not affect the exit code."
}

// needsFixReview is needsFixReview(fix): a review-marked fix or one only applied when selected by id.
func needsFixReview(fix *jsv.Object) bool {
	return truthy(fix, "requiresReview") || truthy(fix, "requiresExplicitSelection")
}

// Signals is what reportTextFindings sends the parent `loadwise check`: the number of findings a text report
// printed and whether any of them has an automatic fix. Text is false for other formats, which send nothing.
type Signals struct {
	Text              bool
	FindingCount      int
	HasAutomaticFixes bool
	// ReviewPlaces are the places of findings where a `//` comment would not work.
	ReviewPlaces []reviewcomment.Place
}

func textSignals(findings []*jsv.Object, placeOf func(*jsv.Object) reviewcomment.Place) Signals {
	return reportSignals(findings, findings, placeOf)
}

// Review-only entries still need the correct comment syntax, even when
// their edits are excluded from the suggested automatic fix command.
func reportSignals(findings, fixCandidates []*jsv.Object, placeOf func(*jsv.Object) reviewcomment.Place) Signals {
	signals := Signals{Text: true, FindingCount: len(findings)}
	if placeOf != nil {
		for _, finding := range findings {
			place := placeOf(finding)
			if place != reviewcomment.Statement && !slices.Contains(signals.ReviewPlaces, place) {
				signals.ReviewPlaces = append(signals.ReviewPlaces, place)
			}
		}
	}
	for _, finding := range fixCandidates {
		fix := objectOf(finding.Get("fix"))
		changes, _ := field(fix, "changes").([]any)
		if len(changes) > 0 && !needsFixReview(fix) {
			signals.HasAutomaticFixes = true
			break
		}
	}
	return signals
}

// Baseline is what a baseline run reports beside the findings: how many it hid, and how many entries were stale
// (nil when a partial scan cannot tell).
type Baseline struct {
	Hidden int
	Stale  *int
}

// BaselineNoteLines is baselineNoteLines.
func BaselineNoteLines(baseline Baseline) []string {
	lines := []string{jskit.NumberToString(float64(baseline.Hidden)) + " baseline findings hidden."}
	switch {
	case baseline.Stale == nil:
		lines = append(lines, "Checking for stale baseline entries requires a full scan with the original settings.")
	case *baseline.Stale != 0:
		lines = append(lines, jskit.NumberToString(float64(*baseline.Stale))+
			" stale baseline entries were absent from this scan. Check the original scan settings before refreshing the baseline.")
	}
	return lines
}

// BaselineFromObject reads a recorded or JSON baseline result ({ hidden, stale, ... }); nil for undefined.
func BaselineFromObject(value jsv.Value) *Baseline {
	object := objectOf(value)
	if object == nil {
		return nil
	}
	hidden, _ := object.Int("hidden")
	baseline := &Baseline{Hidden: hidden}
	if stale, ok := object.Int("stale"); ok {
		baseline.Stale = &stale
	}
	return baseline
}

// Renderer renders a structured format other than text and JSON (SARIF, GitHub, ...) from report entries; the
// formats package provides it. An empty result prints nothing.
type Renderer func(format string, entries []Entry) string

// Entry is one checker's report for a Renderer, as the JavaScript ReportEntry.
type Entry struct {
	Pillar              string
	Root                string
	RepositoryDirectory string
	Report              *jsv.Object
	// Coverage is { status, reason } or { status, exitCode }; nil when complete.
	Coverage *jsv.Object
}
