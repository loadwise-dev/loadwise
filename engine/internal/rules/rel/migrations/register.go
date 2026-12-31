package migrations

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

const unitID = "R-rel-migrations"

var postgresRules = []string{
	"migration-index-not-concurrent", "migration-concurrent-in-transaction", "migration-not-null-without-default",
	"migration-volatile-default", "migration-column-type-rewrite", "migration-set-not-null-scan",
	"migration-constraint-not-valid", "migration-constraint-without-index", "migration-breaking-drop",
	"migration-breaking-rename", "migration-missing-lock-timeout", "migration-table-access-exclusive-lock",
	"migration-table-rewrite-command", "migration-unparsed",
}

func init() {
	rule.RegisterDirect(
		rule.Direct{
			Checker: "rel",
			Entry:   "checkPostgresUnit",
			Unit:    unitID,
			Rules:   postgresRules,
			Run:     replayCheckPostgresUnit,
		},
		rule.Direct{
			Checker: "rel",
			Entry:   "checkMysqlUnit",
			Unit:    unitID,
			Rules: []string{"migration-breaking-drop", "migration-breaking-rename", "migration-not-null-without-default",
				"migration-mysql-table-copy", "migration-mysql-lock-unspecified"},
			Run: replayCheckMysqlUnit,
		},
		rule.Direct{
			Checker: "rel",
			Entry:   "checkSqliteUnit",
			Unit:    unitID,
			Rules:   []string{"migration-unparsed", "migration-breaking-drop", "migration-breaking-rename"},
			Run:     replayCheckSqliteUnit,
		},
		rule.Direct{
			Checker: "rel",
			Entry:   "checkSqlServerUnit",
			Unit:    unitID,
			Rules:   []string{"migration-breaking-drop", "migration-sqlserver-offline-index"},
			Run:     replayCheckSqlServerUnit,
		},
		// The migration findings of a fix-verification project scan; its rules are the unit checks' rules.
		rule.Direct{
			Checker: "rel",
			Entry:   "checkProjectMigrations",
			Unit:    unitID,
			Run:     replayCheckProjectMigrations,
		},
	)
}

// recordedUnit rebuilds the unit the test passed, annotated with the options the test passed to annotateUnit. A unit
// of SQL text is extracted again from the recorded file; a unit of a code file starts from the operations the
// extractor returned (the exporter records them in the policy before annotateUnit runs).
func recordedUnit(call *rule.DirectCall) (*unit, error) {
	var policy struct {
		Extraction  string `json:"extraction"`
		Dialect     string `json:"dialect"`
		UnitIndex   int    `json:"unitIndex"`
		Framework   string `json:"framework"`
		UnitDialect string `json:"unitDialect"`
		Annotation  *struct {
			InTransaction bool   `json:"inTransaction"`
			Dialect       string `json:"dialect"`
		} `json:"annotation"`
	}
	fields := map[string]any{
		"extraction": &policy.Extraction, "dialect": &policy.Dialect, "unitIndex": &policy.UnitIndex,
		"framework": &policy.Framework, "unitDialect": &policy.UnitDialect, "annotation": &policy.Annotation,
	}
	for name, target := range fields {
		if value, ok := call.Arguments[name]; ok {
			if err := json.Unmarshal(value, target); err != nil {
				return nil, rule.Unsupported("%s policy %s does not decode: %v", call.Entry, name, err)
			}
		}
	}
	if policy.Annotation == nil {
		return nil, rule.Unsupported("%s golden ran its rule on operations annotateUnit never saw", call.Entry)
	}
	var operations []*migrationOperation
	switch policy.Extraction {
	case "extractSqlText":
		text, recorded := call.Files[call.Target]
		if !recorded || policy.UnitIndex != 0 {
			return nil, rule.Unsupported("%s golden does not record the SQL text of unit %d", call.Entry, policy.UnitIndex)
		}
		extraction, err := extractSQLText(text, policy.Dialect, call.OriginalTarget)
		if err != nil {
			return nil, err
		}
		operations = extraction.operations
	case "extractCodeFile":
		text, recorded := call.Files[call.Target]
		if !recorded {
			return nil, rule.Unsupported("%s golden does not record the migration module", call.Entry)
		}
		extraction, err := extractCodeFile(text, call.OriginalTarget, policy.Dialect)
		if err != nil {
			return nil, err
		}
		if policy.UnitIndex < 0 || policy.UnitIndex >= len(extraction.units) {
			return nil, rule.Unsupported("%s golden names unit %d of %d", call.Entry, policy.UnitIndex, len(extraction.units))
		}
		operations = extraction.units[policy.UnitIndex].operations
	default:
		raw, ok := call.Arguments["operations"]
		if !ok {
			return nil, rule.Unsupported("%s golden has no recorded operations (exported before the exporter recorded them)", call.Entry)
		}
		decoded, err := decodeOperations(raw)
		if err != nil {
			return nil, err
		}
		operations = decoded
	}
	for position, operation := range operations {
		operation.position = position
	}
	annotateUnit(operations, policy.Annotation.InTransaction, policy.Annotation.Dialect)
	return &unit{framework: policy.Framework, dialect: policy.UnitDialect, operations: operations}, nil
}

func replayCheckPostgresUnit(call *rule.DirectCall) ([]*rule.Finding, error) {
	unit, err := recordedUnit(call)
	if err != nil {
		return nil, err
	}
	registry := newPostgresRegistry()
	if raw, ok := call.Arguments["registry"]; ok {
		if registry, err = decodePostgresRegistry(raw); err != nil {
			return nil, err
		}
	}
	return checkPostgresUnit(unit, registry), nil
}

func replayCheckMysqlUnit(call *rule.DirectCall) ([]*rule.Finding, error) {
	unit, err := recordedUnit(call)
	if err != nil {
		return nil, err
	}
	return checkMysqlUnit(unit), nil
}

func replayCheckSqliteUnit(call *rule.DirectCall) ([]*rule.Finding, error) {
	unit, err := recordedUnit(call)
	if err != nil {
		return nil, err
	}
	return checkSqliteUnit(unit), nil
}

func replayCheckSqlServerUnit(call *rule.DirectCall) ([]*rule.Finding, error) {
	unit, err := recordedUnit(call)
	if err != nil {
		return nil, err
	}
	return checkSqlServerUnit(unit), nil
}
