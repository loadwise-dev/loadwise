package main

import (
	"bytes"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/dbevidence"
)

func inspectEvidencePlan(input []byte) (*dbevidence.PlanInspection, error) {
	document, err := jskit.JSONParseBytes(bytes.TrimPrefix(input, []byte("\uFEFF")))
	if err != nil {
		return nil, &lwconfig.Error{Message: "Plan file contains invalid JSON.", Usage: true}
	}
	return dbevidence.InspectPlan(document)
}
