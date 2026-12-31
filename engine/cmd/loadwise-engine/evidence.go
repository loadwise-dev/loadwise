package main

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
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
		SQL       string          `json:"sql"`
		// Engine and Statements ask about several statements at once.
		Engine     string   `json:"engine"`
		Statements []string `json:"statements"`
		// The compatibility retry of the standalone polyglot checks.
		Binary string               `json:"binary"`
		Config string               `json:"config"`
		Rules  []string             `json:"rules"`
		Files  []polyglot.RetryFile `json:"files"`
	}
	if err := json.Unmarshal(payload, &request); err != nil {
		return nil, err
	}
	switch request.Operation {
	case "mysqlQueries":
		return dbevidence.MySQLQueries(request.SQL), nil
	case "postgresStatements":
		return dbevidence.PostgresStatements(request.SQL), nil
	case "sqliteStatements":
		return dbevidence.SQLiteStatements(request.SQL), nil
	case "polyglotRetry":
		return polyglot.Retry(context.Background(), request.Binary, request.Config, request.Rules, request.Files), nil
	case "explainChecks":
		return dbevidence.ExplainChecks(request.Engine, request.Statements), nil
	case "catalog", "planFinding", "mysqlPlan":
		document, err := jskit.JSONParseBytes(request.Document)
		if err != nil {
			return nil, err
		}
		switch request.Operation {
		case "mysqlPlan":
			return dbevidence.InspectMySQLPlan(document, request.SQL), nil
		case "planFinding":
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
