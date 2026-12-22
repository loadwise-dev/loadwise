// Package contracts ports the contract comparers of lib/performance/contracts.
package contracts

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const unitID = "R-rel-contracts"

func init() {
	rule.RegisterDirect(
		rule.Direct{
			Checker: "rel",
			Entry:   "compareOpenApi",
			Unit:    unitID,
			Rules:   []string{"api-removed-operation", "api-removed-field", "api-type-changed", "api-required-input", "api-enum-value-removed"},
			Run:     replayCompareOpenApi,
		},
		rule.Direct{
			Checker: "rel",
			Entry:   "compareGraphql",
			Unit:    unitID,
			Rules:   []string{"api-removed-operation", "api-removed-field", "api-type-changed", "api-required-input", "api-enum-value-removed"},
			Run:     replayCompareGraphql,
		},
		rule.Direct{
			Checker: "rel",
			Entry:   "compareDto",
			Unit:    unitID,
			Rules:   []string{"api-removed-field", "api-type-changed", "api-required-input", "api-enum-value-removed"},
			Run:     replayCompareDto,
		},
		rule.Direct{
			Checker: "rel",
			Entry:   "compareProtobuf",
			Unit:    unitID,
			Rules:   []string{"api-removed-operation", "api-removed-field", "api-type-changed", "api-required-input", "api-enum-value-removed"},
			Run:     replayCompareProtobuf,
		},
		rule.Direct{
			Checker: "rel",
			Entry:   "compareTrpc",
			Unit:    unitID,
			Rules:   []string{"api-removed-operation", "api-removed-field", "api-type-changed", "api-required-input", "api-enum-value-removed"},
			Run:     replayCompareTrpc,
		},
	)
}

// contractTexts finds the recorded old and new versions of the compared file: the exporter writes them to
// old/<file> and new/<file>, and the target is the new one.
func contractTexts(call *rule.DirectCall, file string) (base string, oldText string, newText string, err error) {
	target := strings.ReplaceAll(call.Target, "\\", "/")
	if !strings.HasSuffix(target, "/new/"+file) {
		return "", "", "", rule.Unsupported("%s golden target %s is not new/%s", call.Entry, call.Target, file)
	}
	base = strings.TrimSuffix(target, "new/"+file)
	newText, hasNew := call.Files[call.Target]
	oldText, hasOld := recordedFile(call, base+"old/"+file)
	if !hasNew || !hasOld {
		return "", "", "", rule.Unsupported("%s golden is missing a recorded version of %s", call.Entry, file)
	}
	return base, oldText, newText, nil
}

func recordedFile(call *rule.DirectCall, name string) (string, bool) {
	if text, ok := call.Files[name]; ok {
		return text, true
	}
	for recorded, text := range call.Files {
		if strings.ReplaceAll(recorded, "\\", "/") == name {
			return text, true
		}
	}
	return "", false
}

func replayCompareGraphql(call *rule.DirectCall) ([]*rule.Finding, error) {
	_, oldText, newText, err := contractTexts(call, "schema.graphql")
	if err != nil {
		return nil, err
	}
	return compareGraphql(oldText, newText)
}

// replayCompareOpenApi passes reference options when the test did (the exporter then records entryFile), serves
// readDocument from the recorded reads and answers reportFindings with the recorded answers in call order.
func replayCompareOpenApi(call *rule.DirectCall) ([]*rule.Finding, error) {
	var options *referenceOptions
	file := "openapi.json"
	if raw, ok := call.Arguments["entryFile"]; ok {
		options = &referenceOptions{}
		if err := json.Unmarshal(raw, &options.entryFile); err != nil {
			return nil, rule.Unsupported("compareOpenApi entryFile is not a string")
		}
		file = options.entryFile
	}
	base, oldText, newText, err := contractTexts(call, file)
	if err != nil {
		return nil, err
	}
	var answers []any
	unanswered := false
	if options != nil {
		options.readDocument = func(side string, name string) (string, bool) {
			return recordedFile(call, base+side+"/"+name)
		}
		if raw, ok := call.Arguments["reportFindings"]; ok {
			if err := json.Unmarshal(raw, &answers); err != nil {
				return nil, rule.Unsupported("compareOpenApi reportFindings answers are not a list")
			}
			options.reportFindings = func() any {
				if len(answers) == 0 {
					unanswered = true
					return nil
				}
				answer := answers[0]
				answers = answers[1:]
				return answer
			}
		}
	}
	findings, err := compareOpenApi(oldText, newText, options)
	if err == nil && unanswered {
		return nil, rule.Unsupported("compareOpenApi called reportFindings more often than the test recorded")
	}
	return findings, err
}

// recordedRead is one call a comparer made to its reader, and the recorded file it was answered with ("" for none).
type recordedRead struct {
	Parameters []string `json:"parameters"`
	Key        *string  `json:"key"`
}

// recordedReads answers a reader by the arguments the test's own reader was called with.
func recordedReads(call *rule.DirectCall, base string) (func(parameters ...string) (name string, text string, found bool), error) {
	var reads []recordedRead
	if raw, ok := call.Arguments["reads"]; ok {
		if err := json.Unmarshal(raw, &reads); err != nil {
			return nil, rule.Unsupported("%s reads are not a list of calls", call.Entry)
		}
	}
	return func(parameters ...string) (string, string, bool) {
		for _, read := range reads {
			if read.Key == nil || !slices.Equal(read.Parameters, parameters) {
				continue
			}
			text, found := recordedFile(call, base+*read.Key)
			_, name, _ := strings.Cut(*read.Key, "/")
			return name, text, found
		}
		return "", "", false
	}, nil
}

func replayCompareDto(call *rule.DirectCall) ([]*rule.Finding, error) {
	var options dtoOptions
	var className string
	var roles []string
	for name, into := range map[string]any{"className": &className, "roles": &roles, "forbidsUnknownInput": &options.forbidsUnknownInput} {
		if raw, ok := call.Arguments[name]; ok {
			if err := json.Unmarshal(raw, into); err != nil {
				return nil, rule.Unsupported("compareDto %s has an unexpected type", name)
			}
		}
	}
	_, file, found := strings.Cut(strings.ReplaceAll(call.Target, "\\", "/"), "/new/")
	if !found {
		return nil, rule.Unsupported("compareDto golden target %s is not under new/", call.Target)
	}
	base, oldText, newText, err := contractTexts(call, file)
	if err != nil {
		return nil, err
	}
	answer, err := recordedReads(call, base)
	if err != nil {
		return nil, err
	}
	options.file = file
	options.readModule = func(side string, fromFile string, specifier string) (moduleSource, bool) {
		name, text, found := answer(side, fromFile, specifier)
		return moduleSource{file: name, text: text}, found
	}
	roleSet := map[string]bool{}
	for _, role := range roles {
		roleSet[role] = true
	}
	return compareDto(oldText, newText, className, roleSet, options)
}

func replayCompareProtobuf(call *rule.DirectCall) ([]*rule.Finding, error) {
	_, file, found := strings.Cut(strings.ReplaceAll(call.Target, "\\", "/"), "/new/")
	if !found {
		return nil, rule.Unsupported("compareProtobuf golden target %s is not under new/", call.Target)
	}
	base, oldText, newText, err := contractTexts(call, file)
	if err != nil {
		return nil, err
	}
	answer, err := recordedReads(call, base)
	if err != nil {
		return nil, err
	}
	var moves struct {
		MovedRPCs recordedSet `json:"movedRpcs"`
	}
	if raw, ok := call.Arguments["moves"]; ok {
		if err := json.Unmarshal(raw, &moves); err != nil {
			return nil, rule.Unsupported("compareProtobuf moves have an unexpected shape")
		}
	}
	read := func(side string, dependency string) (string, bool) {
		_, text, found := answer(side, dependency)
		return text, found
	}
	var findings []*rule.Finding
	err = contractPanic(func() {
		findings = compareProtobuf(protoRevision{oldText, newText, file}, read, moves.MovedRPCs.members(), nil).findings
	})
	return findings, err
}

func replayCompareTrpc(call *rule.DirectCall) ([]*rule.Finding, error) {
	_, file, found := strings.Cut(strings.ReplaceAll(call.Target, "\\", "/"), "/new/")
	if !found {
		return nil, rule.Unsupported("compareTrpc golden target %s is not under new/", call.Target)
	}
	base, oldText, newText, err := contractTexts(call, file)
	if err != nil {
		return nil, err
	}
	answer, err := recordedReads(call, base)
	if err != nil {
		return nil, err
	}
	var movedExports recordedSet
	if raw, ok := call.Arguments["moves"]; ok {
		if err := json.Unmarshal(raw, &movedExports); err != nil {
			return nil, rule.Unsupported("compareTrpc moves have an unexpected shape")
		}
	}
	read := func(side string, fromFile string, specifier string) (moduleSource, bool) {
		name, text, found := answer(side, fromFile, specifier)
		return moduleSource{file: name, text: text}, found
	}
	var findings []*rule.Finding
	err = contractPanic(func() { findings = compareTrpc(oldText, newText, file, read, movedExports.members()).findings })
	return findings, err
}

// recordedSet is how the recording writes a JavaScript Set.
type recordedSet struct {
	Names []string `json:"$set"`
}

func (set recordedSet) members() map[string]bool {
	members := map[string]bool{}
	for _, name := range set.Names {
		members[name] = true
	}
	return members
}
