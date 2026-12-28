package engine

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// The fixture exporter records only calls actually observed while the JS scanner ran. Keep an absent callback
// distinct from a callback returning false on every file.
type maintCallback[Result any] struct {
	Calls []struct {
		Args   []json.RawMessage
		Result Result
	}
}

func (callback *maintCallback[Result]) table() (map[string]Result, error) {
	if callback == nil {
		return nil, nil
	}
	values := make(map[string]Result)
	for _, call := range callback.Calls {
		if len(call.Args) == 0 {
			return nil, unsupported("missing file argument in recorded callback")
		}
		var file string
		if err := json.Unmarshal(call.Args[0], &file); err != nil {
			return nil, err
		}
		values[file] = call.Result
	}
	return values, nil
}

func replayMaintScan(golden *fixtureGolden, fileSystem *maintFixtureFS, root string) ([]json.RawMessage, error) {
	var input struct {
		protocol.MaintPolicy
		LimitsFor *maintCallback[model.AnalysisLimits]
	}
	if err := json.Unmarshal(golden.Policy["policy"], &input); err != nil {
		return nil, err
	}
	var options struct {
		IndexIdentifiers bool
		InScope          *maintCallback[bool]
		// A number, or {"$number": "Infinity"} for a test that keeps the scan on one thread.
		ParallelFrom any
	}
	if raw := golden.Policy["options"]; raw != nil {
		if err := json.Unmarshal(raw, &options); err != nil {
			return nil, err
		}
	}
	request := protocol.MaintRequest{Root: root, Policy: input.MaintPolicy}
	var err error
	if golden.Entry == "scanChangedFiles" {
		if err := json.Unmarshal(golden.Policy["changedFiles"], &request.ChangedFiles); err != nil {
			return nil, err
		}
		// The caller scans the whole project instead once this many files changed.
		if threshold, isNumber := options.ParallelFrom.(float64); isNumber && distinctCount(request.ChangedFiles) >= int(threshold) {
			request.ChangedFiles = nil
		}
	}
	request.Policy.LimitsFor, err = input.LimitsFor.table()
	if err != nil {
		return nil, err
	}
	request.Options.IndexIdentifiers = options.IndexIdentifiers
	request.Options.InScope, err = options.InScope.table()
	if err != nil {
		return nil, err
	}
	program := &rule.Program{Scan: fileSystem.scan, FS: fileSystem}
	policy := maintPolicy(request.Policy)
	var writeError error
	if raw := golden.MaintConfig["limitsForWrites"]; raw != nil {
		var writes map[string]map[string]string
		if err := json.Unmarshal(raw, &writes); err != nil {
			return nil, err
		}
		limitsFor := policy.LimitsFor
		policy.LimitsFor = func(file string) model.AnalysisLimits {
			for name, text := range writes[file] {
				if writeError == nil {
					writeError = fileSystem.WriteFile(maintPath(name), text)
				}
			}
			delete(writes, file)
			return limitsFor(file)
		}
	}
	report, err := scanMaintWithPolicy(program, request, policy)
	if writeError != nil {
		return nil, writeError
	}
	// The exporter records Windows sandbox paths.
	if diagnostic, ok := err.(maintinputs.ConfigError); ok && strings.HasPrefix(diagnostic.Filename, maintBase+"/") {
		diagnostic.Filename = "<root>" + strings.ReplaceAll(strings.TrimPrefix(diagnostic.Filename, maintBase), "/", "\\")
		return nil, diagnostic
	}
	if err != nil {
		return nil, err
	}
	golden.ReplayedResult, err = maintScanMetadata(report)
	if err != nil {
		return nil, err
	}
	return maintFindings(report.Findings)
}

// The exporter stores findings separately from the other properties of SourceScan.
// Reuse the production wire format so fixture comparisons also catch transport regressions.
func maintScanMetadata(report model.SourceScan) (json.RawMessage, error) {
	result := maintReply(report)
	result.Delete("findings")
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return bytes.ReplaceAll(raw, []byte(maintBase), []byte("<root>")), nil
}

func distinctCount(names []string) int {
	distinct := slices.Clone(names)
	slices.Sort(distinct)
	return len(slices.Compact(distinct))
}
