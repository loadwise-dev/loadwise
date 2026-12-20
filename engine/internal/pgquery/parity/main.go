// Command parity is the Go half of parity.mjs: it parses what the Node half wrote with the engine's parser and
// writes the outcomes back. Development tool only; it is not part of the engine binary.
//
//	parity -statements <in.json> <out.json>   pgquery.ParseSync on each query of a JSON string array
//	parity -files <in.json> <out.json>        sql.ParseStatements on each file of a JSON path array
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

type parseOutcome struct {
	Tree   *string `json:"tree,omitempty"`
	Error  *string `json:"error,omitempty"`
	Cursor *int    `json:"cursor,omitempty"`
}

type statementError struct {
	Message string `json:"message"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
}

type statementOutcome struct {
	Kind   *string         `json:"kind"`
	Line   int             `json:"line"`
	Column int             `json:"column"`
	Text   string          `json:"text"`
	Node   map[string]any  `json:"node"`
	Error  *statementError `json:"error,omitempty"`
}

func readJSON(path string, target any) {
	content, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	if err := json.Unmarshal(content, target); err != nil {
		panic(err)
	}
}

func writeJSON(path string, value any) {
	content, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		panic(err)
	}
}

func parseQueries(queries []string) []parseOutcome {
	outcomes := make([]parseOutcome, len(queries))
	for index, query := range queries {
		tree, err := pgquery.ParseSync(query)
		if err == nil {
			outcomes[index].Tree = &tree
			continue
		}
		message := err.Error()
		outcomes[index].Error = &message
		if sqlError, ok := errors.AsType[*pgquery.SqlError](err); ok {
			outcomes[index].Cursor = &sqlError.Cursor
		}
	}
	return outcomes
}

func parseFiles(paths []string) [][]statementOutcome {
	outcomes := make([][]statementOutcome, len(paths))
	for index, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			panic(err)
		}
		statements := []statementOutcome{}
		for _, statement := range sql.ParseStatements(string(content)) {
			outcome := statementOutcome{Kind: statement.Kind, Line: statement.Line, Column: statement.Column, Text: statement.Text, Node: statement.Node}
			if statement.Error != nil {
				outcome.Error = &statementError{Message: statement.Error.Message, Line: statement.Error.Line, Column: statement.Error.Column}
			}
			statements = append(statements, outcome)
		}
		outcomes[index] = statements
	}
	return outcomes
}

func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: parity -statements|-files <in.json> <out.json>")
		os.Exit(2)
	}
	start := time.Now()
	if err := pgquery.Load(); err != nil {
		panic(err)
	}
	loaded := time.Since(start)
	start = time.Now()
	var count int
	switch os.Args[1] {
	case "-statements":
		var queries []string
		readJSON(os.Args[2], &queries)
		count = len(queries)
		writeJSON(os.Args[3], parseQueries(queries))
	case "-files":
		var paths []string
		readJSON(os.Args[2], &paths)
		count = len(paths)
		writeJSON(os.Args[3], parseFiles(paths))
	default:
		fmt.Fprintln(os.Stderr, "unknown mode "+os.Args[1])
		os.Exit(2)
	}
	fmt.Fprintf(os.Stderr, "load %d ms, %d inputs in %d ms\n", loaded.Milliseconds(), count, time.Since(start).Milliseconds())
}
