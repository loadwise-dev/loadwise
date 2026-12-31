package main

import (
	"bytes"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
)

func inspectEvidenceTraces(input []byte, threshold int) (*evidencefrontendseo.TraceInspection, error) {
	document, err := jskit.JSONParseBytes(bytes.TrimPrefix(input, []byte("\uFEFF")))
	if err != nil {
		return nil, &lwconfig.Error{Message: "Trace file contains invalid JSON.", Usage: true}
	}
	return evidencefrontendseo.InspectTraces(document, threshold)
}
