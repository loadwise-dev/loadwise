package main

import (
	"encoding/json"
	"errors"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/dbevidence"
)

// Standalone exports and plans measured during a database check use the same
// scan. A database check can send many plans through a single serve process.
func init() {
	engine.RegisterScanKind(engine.ScanKind{Name: "evidence", Handler: inspectEvidence})
}

func inspectEvidence(_ *engine.KindRun, payload json.RawMessage) (any, error) {
	var request struct {
		Operation string          `json:"operation"`
		Document  json.RawMessage `json:"document"`
		Threshold int             `json:"threshold"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return nil, err
	}
	switch request.Operation {
	case "catalog", "planFinding":
		document, err := jskit.JSONParseBytes(request.Document)
		if err != nil {
			return nil, err
		}
		if request.Operation == "planFinding" {
			return dbevidence.PlanFinding(document)
		}
		return dbevidence.InspectCatalog(document)
	case "plan":
		return inspectEvidencePlan(request.Document)
	case "traces":
		return inspectEvidenceTraces(request.Document, request.Threshold)
	default:
		return nil, errors.New("unknown performance evidence operation")
	}
}
