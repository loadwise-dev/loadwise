package sitefix

import (
	"fmt"
	"runtime"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

const (
	// Hunks longer than this stop being a readable inline fix; the rule example is shown instead.
	maxHunkLines = 14
	// Edits closer than this many lines print as one hunk so the reader sees the code between them.
	hunkJoinDistance = 3
	// A created file, such as a migration, is shown whole; past this it is no longer a readable inline fix.
	maxCreatedFileLines = 40
	maxBuilderWarnings  = 5
)

// Options are the source site-fix options.
type Options struct {
	// NoComments leaves out the why-comment above the fixed statement (`comments: false`).
	NoComments bool
	// Workers bounds how many findings are built at once; 0 means GOMAXPROCS.
	Workers int
}

// AttachSource builds the fix of every finding whose rule has a builder in registry and sets it as the finding's `fix`.
// Findings are built in parallel and their fixes attached in finding order; findings that already have a fix, and rules
// without a builder, are left untouched. The loader must return the same *File for every name of one file and be safe
// for concurrent use. It returns what the JavaScript writes to stderr: one line per rule whose builder failed.
func AttachSource(findings []*jsv.Object, loader Loader, registry Registry, options Options) string {
	comments := NewComments()
	fixes := make([]*jsv.Object, len(findings))
	failed := make([]bool, len(findings))
	workers := options.Workers
	if workers <= 0 {
		workers = runtime.GOMAXPROCS(0)
	}
	next := make(chan int)
	var group sync.WaitGroup
	for range min(workers, max(len(findings), 1)) {
		group.Add(1)
		go func() {
			defer group.Done()
			for index := range next {
				fixes[index], failed[index] = buildGuarded(findings[index], loader, registry, !options.NoComments, comments)
			}
		}()
	}
	attempts := map[string]int{}
	limited := jskit.NewSet[string]()
	for index, finding := range findings {
		if jsv.Truthy(finding.Get("fix")) {
			continue
		}
		if _, ok := registry[finding.Str("ruleId")]; !ok {
			continue
		}
		// Prisma 8 shares rule IDs with older clients, but its query and schema syntax need different edits.
		if version, ok := finding.Int("prismaVersion"); ok && version == 8 {
			continue
		}
		if finding.Str("schemaGenerator") == "Keystone" {
			continue
		}
		if file := finding.Str("file"); attempts[file] < MaxFixesPerFile {
			attempts[file]++
			next <- index
		} else {
			limited.Add(file)
		}
	}
	close(next)
	group.Wait()

	failedRules := jskit.NewSet[string]()
	var order []string
	for index, finding := range findings {
		if failed[index] {
			ruleID := finding.Str("ruleId")
			if !failedRules.Has(ruleID) {
				failedRules.Add(ruleID)
				order = append(order, ruleID)
			}
		}
		if fixes[index] != nil {
			finding.Set("fix", fixes[index])
		}
	}
	var stderr strings.Builder
	for _, ruleID := range order[:min(len(order), maxBuilderWarnings)] {
		fmt.Fprintf(&stderr, "Could not build an automatic fix for %s.\n", ruleID)
	}
	if len(order) > maxBuilderWarnings {
		fmt.Fprintf(&stderr, "Automatic fix builders failed for %d more rules.\n", len(order)-maxBuilderWarnings)
	}
	for _, file := range limited.Values() {
		stderr.WriteString(LimitNote(file))
	}
	comments.DropConflicting(findings)
	return stderr.String()
}

// LimitNote says that a file has more findings with an automatic fix than one run builds. The rest are listed as
// findings without a fix, which would otherwise read as if they needed a manual change.
func LimitNote(file string) string {
	return fmt.Sprintf("Note: %s has more than %d findings with a possible automatic fix, the limit per run. Apply these fixes, then run again for the rest.\n", file, MaxFixesPerFile)
}

// MaxFixesPerFile bounds the fixes built for one file's findings. Building one reparses the edited file and copies its
// changed rows, so thousands of findings in one generated file took minutes, gigabytes and a gigabyte of output.
const MaxFixesPerFile = 500

// PanicHook, when set, sees each builder failure AttachSource turns into a warning; tests use it to report the cause.
var PanicHook func(finding *jsv.Object, value any)

// buildGuarded is BuildFix with a builder failure reported instead of raised: a builder bug must never hide the finding.
func buildGuarded(finding *jsv.Object, loader Loader, registry Registry, comments bool, record *Comments) (fix *jsv.Object, failed bool) {
	defer func() {
		if value := recover(); value != nil {
			fix, failed = nil, true
			if PanicHook != nil {
				PanicHook(finding, value)
			}
		}
	}()
	return BuildFix(finding, loader, registry, comments, record), false
}

// BuildFix returns the fix of one finding, or nil. Comment rows go to record.
func BuildFix(finding *jsv.Object, loader Loader, registry Registry, comments bool, record *Comments) *jsv.Object {
	ruleID := finding.Str("ruleId")
	build := registry[ruleID]
	if build == nil {
		return nil
	}
	location, ok := Locate(finding, loader)
	if !ok {
		return nil
	}
	// A builder edits a whole TypeScript file, and a component's script block is only part of one.
	if location.HasFile && IsInComponentScript(location.File.Absolute, location.File.Text, location.Offset) {
		return nil
	}
	result := build(Input{
		Finding:  finding,
		Node:     location.Node,
		File:     location.File,
		Offset:   location.Offset,
		Load:     loader,
		Comments: comments,
	})
	if result == nil {
		return nil
	}
	targets := result.Targets
	if targets == nil && location.HasFile {
		targets = []Target{{File: finding.Str("file"), Edits: result.Edits}}
	}
	type commentRow struct {
		file string
		row  int
	}
	var rows []commentRow
	var changes []Change
	for _, target := range targets {
		if target.Create {
			change, ok := createdFileChange(target, loader)
			if !ok {
				return nil
			}
			changes = append(changes, change)
			continue
		}
		targetChanges, comment, row, ok := editedFileChanges(target, builtResult{finding, location, result, loader, comments})
		if !ok {
			return nil
		}
		changes = append(changes, targetChanges...)
		if comment != "" && row >= 0 {
			rows = append(rows, commentRow{file: target.File, row: row})
		}
	}
	unchanged := true
	for _, change := range changes {
		if change.Before != change.After {
			unchanged = false
			break
		}
	}
	if len(changes) == 0 || unchanged {
		return nil
	}
	fix := NewFix(changes, result)
	for _, row := range rows {
		record.Remember(fix, row.file, row.row)
	}
	ApplySafetyTier(ruleID, fix)
	return fix
}

// builtResult is one builder's result for a finding, with what turning its edits into hunks needs.
type builtResult struct {
	finding  *jsv.Object
	location Location
	result   *Result
	loader   Loader
	comments bool
}

// editedFileChanges are the hunks of one edited file, with the why-comment and the row it goes above (-1 for a comment
// the builder wrote itself); false when an edit is invalid or a hunk too long to show.
func editedFileChanges(target Target, built builtResult) ([]Change, string, int, bool) {
	finding, location, result, loader := built.finding, built.location, built.result, built.loader
	targetFile := location.File
	if name, ok := finding.Get("file").(string); !ok || target.File != name {
		targetFile = loader.Load(target.File)
	}
	if targetFile == nil || target.Edits == nil || !ValidFix(targetFile, target.Edits) {
		return nil, "", 0, false
	}
	// A builder that wrote its own comment into the edits, or asked for none, gets no generic one.
	commented := Commented{Edits: HunkEdits(target.Edits), Row: -1}
	switch {
	case result.Comment != "":
		commented.Comment = result.Comment
	case built.comments && !result.OmitWhyComment && location.File != nil && targetFile == location.File:
		commented = WithWhyComment(finding.Str("ruleId"), location.File, target.Edits, location.Offset, result.SeparateEdits)
	}
	joinDistance := hunkJoinDistance
	if result.SeparateEdits {
		joinDistance = 0
	}
	var changes []Change
	for _, hunk := range Hunks(targetFile, commented.Edits, joinDistance) {
		codeAfter := WithoutComment(hunk.After, commented.Comment)
		if lineCount(hunk.Before) > maxHunkLines || lineCount(codeAfter) > maxHunkLines {
			return nil, "", 0, false
		}
		hunk.Before, hunk.After = Normalize(hunk.Before), Normalize(hunk.After)
		changes = append(changes, hunk)
	}
	return changes, commented.Comment, commented.Row, true
}

// createdFileChange returns a new file, kept when it is short, absent or already identical, and parses when it is
// JavaScript or TypeScript.
func createdFileChange(target Target, loader Loader) (Change, bool) {
	if jskit.Trim(target.Text) == "" {
		return Change{}, false
	}
	after := Normalize(target.Text)
	if lineCount(after) > maxCreatedFileLines {
		return Change{}, false
	}
	existing := loader.Load(target.File)
	// An identical file is kept as a fix so applying it reports "already applied" rather than vanishing.
	if existing != nil && Normalize(existing.Text) != after {
		return Change{}, false
	}
	if kind := ScriptKindOf(target.File); kind != core.ScriptKindUnknown {
		absolute := target.File
		if existing != nil {
			absolute = existing.Absolute
		}
		if ParseErrorCount(absolute, kind, after) > 0 {
			return Change{}, false
		}
	}
	return Change{File: target.File, Line: 1, Before: "", After: after, Create: true}, true
}

func lineCount(text string) int { return strings.Count(text, "\n") + 1 }
