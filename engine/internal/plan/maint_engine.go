package plan

import (
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// undefinedMarkerKey is undefinedMarkerKey of go-engine.ts: the engine writes a finding key whose value is undefined
// as {"$undefined": true}.
const undefinedMarkerKey = "$undefined"

// maintUnsupported is why the maint child of check cannot run in this process, "" when it can: the plan already
// leaves out changed lines, --watch and --write-baseline, so only --baseline remains.
func maintUnsupported(check *lwconfig.CheckOptions) string {
	if check.Baseline.Baseline != nil {
		return "maint with --baseline"
	}
	return ""
}

// answer runs the planned request through Options.Engine and fills run.scan: runScanKind and the rest of scanInGo,
// withoutSourceDetails and the ignored-sources note of scanProject.
func (run *maintRun) answer(options Options, planned *maintPlanned) {
	scan := run.scan
	scan.Timings.Listing, scan.Timings.Marshal = run.listing, run.marshal
	var replies []*protocol.Reply
	var err error
	if run.unsupported == "" && run.err == nil {
		started := time.Now()
		replies, err = options.Engine([]byte(run.request))
		scan.Timings.Engine = time.Since(started)
	}
	// Before anything of the scan is read: a failed analysis wins over it, and its notes precede the engine's.
	run.settlePolyglot()
	scan.Stderr = append(scan.Stderr, run.notes...)
	switch {
	case run.unsupported != "":
		scan.Unsupported = run.unsupported
		return
	case run.err != nil:
		scan.Err = run.err
		return
	case err != nil:
		scan.Unsupported = "a maint engine request that failed (" + err.Error() + ")"
		return
	}
	started := time.Now()
	defer func() { scan.Timings.Answer = time.Since(started) }()
	var answer *protocol.Reply
	for _, reply := range replies {
		if (reply.Kind == "scan" || reply.Kind == "error") && reply.Scan == "maint" {
			answer = reply
			break
		}
	}
	switch {
	case answer == nil:
		scan.Unsupported = "a maint engine request without an answer"
		return
	case answer.Kind == "error":
		scan.Unsupported = "a maint scan the engine failed (" + answer.Message + ")"
		return
	}
	value, err := jsv.Parse(string(answer.Result))
	result, _ := value.(*jsv.Object)
	if err != nil || result == nil {
		scan.Unsupported = "a maint engine result that is not an object"
		return
	}
	scan.Stderr = append(scan.Stderr, noteLines(answer.Notes)...)
	findings, _ := result.Array("findings")
	for _, item := range findings {
		if finding, ok := item.(*jsv.Object); ok {
			restoreUndefinedKeys(finding)
		}
	}
	identifierIndex := result.Get("identifierIndex")
	identifierWitnesses := result.Get("identifierWitnesses")
	ignoredAllSources := result.Get("ignoredAllSources")
	for _, key := range []string{"identifierIndex", "identifierWitnesses", "ignoredAllSources", "projectFiles"} {
		result.Delete(key)
	}
	complete := planned.reusable && !lengthTruthy(result.Get("skippedFiles")) &&
		!lengthTruthy(result.Get("skippedRules")) && !lengthTruthy(result.Get("partialRules"))
	previewIdentifiers := planned.previewIdentifiers && planned.reusable
	switch {
	case jsv.Truthy(identifierIndex):
		scan.IdentifierIndex = pairsOf(identifierIndex, func(value jsv.Value) string { text, _ := value.(string); return text })
		if complete {
			scan.ProjectFiles = planned.inventory
		}
	case previewIdentifiers && complete && jsv.Truthy(identifierWitnesses):
		scan.IdentifierWitnesses = pairsOf(identifierWitnesses, stringItems)
		scan.ProjectFiles = planned.inventory
	}
	if jsv.Truthy(ignoredAllSources) {
		scan.Stderr = append(scan.Stderr, `Note: every source file matches "ignore" in `+planned.settings.Filename+
			"; no files were left to check.")
	}
	scan.Report = result
	scan.Settings = planned.settings
	scan.Ignore = planned.ignore
	scan.Boundaries = folderBoundaries(planned.boundaries)
	scan.WorkspaceFolders = planned.workspaceFolders
}

// noteLines is noteLines of go-engine.ts for one scan's notes in a fresh process: a keyed note prints once per key.
func noteLines(notes []protocol.Note) []string {
	lines := make([]string, 0, len(notes))
	printed := map[string]bool{}
	for _, note := range notes {
		if note.Key != "" {
			if printed[note.Key] {
				continue
			}
			printed[note.Key] = true
		}
		lines = append(lines, note.Line)
	}
	return lines
}

// restoreUndefinedKeys is restoreUndefinedKeys of go-engine.ts.
func restoreUndefinedKeys(finding *jsv.Object) {
	for _, member := range finding.Members() {
		if marker, ok := member.Value.(*jsv.Object); ok && marker.Get(undefinedMarkerKey) == true {
			finding.Set(member.Key, jsv.Undefined)
		}
	}
}

// lengthTruthy is `value?.length` in a condition.
func lengthTruthy(value jsv.Value) bool {
	switch typed := value.(type) {
	case []any:
		return len(typed) > 0
	case string:
		return typed != ""
	case *jsv.Object:
		return jsv.Truthy(typed.Get("length"))
	}
	return false
}

// pairsOf is `new Map(entries)` for an array of [key, value] pairs.
func pairsOf[Value any](entries jsv.Value, convert func(jsv.Value) Value) map[string]Value {
	items, _ := entries.([]any)
	pairs := make(map[string]Value, len(items))
	for _, item := range items {
		pair, _ := item.([]any)
		if len(pair) < 2 {
			continue
		}
		if key, ok := pair[0].(string); ok {
			pairs[key] = convert(pair[1])
		}
	}
	return pairs
}

func stringItems(value jsv.Value) []string {
	items, _ := value.([]any)
	texts := make([]string, 0, len(items))
	for _, item := range items {
		if text, ok := item.(string); ok {
			texts = append(texts, text)
		}
	}
	return texts
}

// folderBoundaries are the validated policy boundaries as the site fixes take them.
func folderBoundaries(boundaries []any) []model.FolderBoundary {
	folders := make([]model.FolderBoundary, 0, len(boundaries))
	for _, item := range boundaries {
		boundary, ok := item.(*rule.Object)
		if !ok {
			continue
		}
		fromValue, _ := boundary.Get("from")
		disallowValue, _ := boundary.Get("disallow")
		from, _ := fromValue.(string)
		disallow, _ := disallowValue.([]any)
		folder := model.FolderBoundary{From: from}
		for _, name := range disallow {
			if text, ok := name.(string); ok {
				folder.Disallow = append(folder.Disallow, text)
			}
		}
		folders = append(folders, folder)
	}
	return folders
}
