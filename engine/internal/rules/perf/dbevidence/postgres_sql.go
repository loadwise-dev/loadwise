package dbevidence

// What the database check asks about SQL text before a statement may reach a server.

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	sqltext "github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

// ExplainCandidate says what one statement is, or why it could not be read.
type ExplainCandidate struct {
	Error               *model.ParseErrorInfo `json:"-"`
	Kind                *string               `json:"kind"`
	HasInto             bool                  `json:"hasInto"`
	HasLockingClause    bool                  `json:"hasLockingClause"`
	HasDataModifyingCte bool                  `json:"hasDataModifyingCte"`
}

type parseError struct {
	Message string `json:"message"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
}

// Answer is the candidate as the database check reads it: an error alone, or the description.
func (candidate ExplainCandidate) Answer() any {
	if candidate.Error != nil {
		return map[string]any{"error": parseError(*candidate.Error)}
	}
	return candidate
}

// PostgresStatement is one statement of a `perf db --queries` file.
type PostgresStatement struct {
	Text   string      `json:"text"`
	Line   int         `json:"line"`
	Column int         `json:"column"`
	Kind   *string     `json:"kind"`
	Error  *parseError `json:"error,omitempty"`
	// Candidate answers for a SELECT, so explaining it needs no further request.
	Candidate any `json:"candidate,omitempty"`
}

// PostgresStatements splits and parses a script.
func PostgresStatements(script string) []PostgresStatement {
	statements := []PostgresStatement{}
	for _, parsed := range sqltext.ParseStatements(script) {
		statement := PostgresStatement{Text: parsed.Text, Line: parsed.Line, Column: parsed.Column, Kind: parsed.Kind}
		if parsed.Error != nil {
			converted := parseError(*parsed.Error)
			statement.Error = &converted
		} else if parsed.Kind != nil && *parsed.Kind == "SelectStmt" {
			statement.Candidate = PostgresExplainCandidate(parsed.Text).Answer()
		}
		statements = append(statements, statement)
	}
	return statements
}

// PostgresExplainCandidate reads text a user wants to EXPLAIN: it must be exactly one statement.
func PostgresExplainCandidate(sql string) ExplainCandidate {
	parsed := sqltext.ParseStatements(sql)
	if len(parsed) != 1 {
		return ExplainCandidate{Error: &model.ParseErrorInfo{Message: "Expected one statement, found " + strconv.Itoa(len(parsed)) + ".", Line: 1, Column: 1}}
	}
	statement := parsed[0]
	if statement.Error != nil {
		return ExplainCandidate{Error: statement.Error}
	}
	candidate := ExplainCandidate{Kind: statement.Kind}
	node := map[string]any(statement.Node)
	if selectBody, ok := node["SelectStmt"].(map[string]any); ok {
		// The select itself plus its UNION and INTERSECT arms and subqueries.
		bodies := append([]any{selectBody}, collectNodes(selectBody, "SelectStmt", "larg", "rarg")...)
		candidate.HasLockingClause = len(collectNodes(selectBody, "LockingClause")) > 0
		for _, body := range bodies {
			fields, _ := body.(map[string]any)
			candidate.HasInto = candidate.HasInto || truthy(fields["intoClause"])
			locking, _ := fields["lockingClause"].([]any)
			candidate.HasLockingClause = candidate.HasLockingClause || len(locking) > 0
		}
	}
	for _, expression := range collectNodes(node, "CommonTableExpr") {
		fields, _ := expression.(map[string]any)
		query, _ := fields["ctequery"].(map[string]any)
		for kind := range query {
			candidate.HasDataModifyingCte = candidate.HasDataModifyingCte || kind != "SelectStmt"
		}
	}
	return candidate
}

// collectNodes finds, at any depth, the values under the given keys.
func collectNodes(value any, keys ...string) []any {
	found := []any{}
	switch typed := value.(type) {
	case []any:
		for _, item := range typed {
			found = append(found, collectNodes(item, keys...)...)
		}
	case map[string]any:
		for key, child := range typed {
			for _, wanted := range keys {
				if key == wanted {
					found = append(found, child)
				}
			}
			found = append(found, collectNodes(child, keys...)...)
		}
	}
	return found
}
