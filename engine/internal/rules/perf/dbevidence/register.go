// Package dbevidence ports the database evidence functions: EXPLAIN plan inspection, catalog checks for PostgreSQL
// and MySQL, the planner-estimate finding and the MongoDB inspection.
package dbevidence

import (
	"encoding/json"
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const unitID = "R-perf-db-evidence"

func init() {
	rule.RegisterDirect(
		rule.Direct{
			Checker: "perf",
			Entry:   "inspectPlan",
			Unit:    unitID,
			Rules:   []string{"pg-sequential-scan", "pg-disk-sort", "pg-deep-offset", "mongo-collection-scan", "mongo-disk-sort", "mongo-deep-skip"},
			Run:     replayInspectPlan,
		},
		rule.Direct{
			Checker: "perf",
			Entry:   "planFinding",
			Unit:    unitID,
			Rules:   []string{"db-slow-query-plan", "db-missing-index"},
			Run:     replayPlanFinding,
		},
		rule.Direct{
			Checker: "perf",
			Entry:   "postgresCatalogFindings",
			Unit:    unitID,
			Rules:   []string{"db-unindexed-foreign-key", "db-unused-index", "db-duplicate-index", "db-seq-scan-heavy-table"},
			Run:     replayPostgresCatalogFindings,
		},
		rule.Direct{
			Checker: "perf",
			Entry:   "mysqlCatalogFindings",
			Unit:    unitID,
			Rules:   []string{"db-unused-index", "db-duplicate-index"},
			Run:     replayMysqlCatalogFindings,
		},
		rule.Direct{
			Checker: "perf",
			Entry:   "inspectMongo",
			Unit:    unitID,
			Rules:   []string{"db-unused-index", "db-duplicate-index", "mongo-collection-scan-observed"},
			Run:     replayInspectMongo,
		},
	)
}

// targetDocument is the decoded input the exporter wrote to the golden's target file.
func targetDocument(call *rule.DirectCall) (any, error) {
	text, ok := call.Files[call.Target]
	if !ok {
		return nil, rule.Unsupported("%s golden has no target file %s", call.Entry, call.Target)
	}
	document, err := jskit.JSONParse(text)
	if err != nil {
		return nil, err
	}
	return decodeInput(document), nil
}

// argument is one policy value; present is false when the test left it out.
func argument(call *rule.DirectCall, name string) (any, bool, error) {
	raw, ok := call.Arguments[name]
	if !ok {
		return nil, false, nil
	}
	value, err := jskit.JSONParse(string(raw))
	if err != nil {
		return nil, false, err
	}
	return decodeInput(value), true, nil
}

func optionalDays(call *rule.DirectCall, name string) (*float64, error) {
	value, present, err := argument(call, name)
	if err != nil || !present {
		return nil, err
	}
	number, ok := numberOf(value)
	if !ok {
		return nil, rule.Unsupported("%s %s is not a number", call.Entry, name)
	}
	return &number, nil
}

func replayInspectPlan(call *rule.DirectCall) ([]*rule.Finding, error) {
	document, err := targetDocument(call)
	if err != nil {
		return nil, err
	}
	inspection, err := InspectPlan(document)
	if err != nil {
		return nil, err
	}
	return inspection.Findings, nil
}

func replayPlanFinding(call *rule.DirectCall) ([]*rule.Finding, error) {
	document, err := targetDocument(call)
	if err != nil {
		return nil, err
	}
	input, ok := asRecord(document)
	if !ok {
		return nil, rule.Unsupported("planFinding input is not an object")
	}
	finding, err := planFinding(input)
	if err != nil {
		return nil, err
	}
	return []*rule.Finding{finding}, nil
}

func replayPostgresCatalogFindings(call *rule.DirectCall) ([]*rule.Finding, error) {
	document, err := targetDocument(call)
	if err != nil {
		return nil, err
	}
	model, err := decodeSchemaModel(document)
	if err != nil {
		return nil, rule.Unsupported("%v", err)
	}
	statsAgeDays, err := optionalDays(call, "statsAgeDays")
	if err != nil {
		return nil, err
	}
	return postgresCatalogFindings(model, statsAgeDays)
}

func replayMysqlCatalogFindings(call *rule.DirectCall) ([]*rule.Finding, error) {
	document, err := targetDocument(call)
	if err != nil {
		return nil, err
	}
	model, err := decodeSchemaModel(document)
	if err != nil {
		return nil, rule.Unsupported("%v", err)
	}
	unused, _, err := argument(call, "unusedIndexes")
	if err != nil {
		return nil, err
	}
	redundant, _, err := argument(call, "redundantIndexes")
	if err != nil {
		return nil, err
	}
	uptimeDays, err := optionalDays(call, "uptimeDays")
	if err != nil {
		return nil, err
	}
	return mysqlCatalogFindings(model, recordRows(unused), recordRows(redundant), uptimeDays), nil
}

func replayInspectMongo(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, ok := call.Files[call.Target]
	if !ok {
		return nil, rule.Unsupported("inspectMongo golden has no target file %s", call.Target)
	}
	document, err := jskit.JSONParse(text)
	if err != nil {
		return nil, err
	}
	gateway, err := newMongoGateway(document)
	if err != nil {
		return nil, rule.Unsupported("%v", err)
	}
	now := math.NaN()
	if raw, ok := call.Arguments["now"]; ok {
		if err := json.Unmarshal(raw, &now); err != nil {
			return nil, rule.Unsupported("inspectMongo now is not a number")
		}
	} else {
		return nil, rule.Unsupported("inspectMongo golden has no recorded clock")
	}
	return inspectMongo(gateway, now)
}
