// Package contracts ports the OpenAPI and GraphQL contract comparers of lib/performance/contracts.
package contracts

import (
	"encoding/json"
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
