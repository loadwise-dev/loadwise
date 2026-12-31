package migrations

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sql"
)

var doBegin = regexp.MustCompile(`(?i)^\s*BEGIN\b`)

// Older Drizzle migrations wrap plain DDL in a block that ignores duplicate
// objects. Only unwrap SQL whose location in the original file is unambiguous.
func simpleDoStatements(statement postgresStatement) ([]postgresStatement, error) {
	var body string
	var start int
	for _, entry := range items(field(statement.node, "DoStmt", "args")) {
		option := field(entry, "DefElem")
		value, _ := stringOf(field(option, "arg", "String", "sval"))
		switch field(option, "defname") {
		case "language":
			if !strings.EqualFold(value, "plpgsql") {
				return nil, nil
			}
		case "as":
			offset, ok := isLocation(field(option, "arg_location"))
			if !ok || offset >= len(statement.text) || statement.text[offset] != '$' {
				return nil, nil
			}
			tagEnd := strings.IndexByte(statement.text[offset+1:], '$')
			start = offset + tagEnd + 2
			if tagEnd < 0 || !strings.HasPrefix(statement.text[start:], value) {
				return nil, nil
			}
			body = value
		}
	}
	begin := doBegin.FindString(body)
	if begin == "" {
		return nil, nil
	}
	body = body[len(begin):]
	start += len(begin)
	// Match the trailer at statement boundaries so strings and comments
	// containing semicolons or exception handlers cannot end the block.
	parts := sql.SplitPostgresStatements(body)
	if len(parts) < 2 {
		return nil, nil
	}
	end := parts[len(parts)-1]
	if !strings.EqualFold(strings.TrimSpace(body[end.Start:end.End]), "end") {
		return nil, nil
	}
	last := parts[len(parts)-2]
	if strings.EqualFold(strings.Join(strings.Fields(body[last.Start:last.End]), " "), "exception when duplicate_object then null") {
		end = last
	}
	inner, err := parsePostgresStatements(newSourceText(body[:end.Start]))
	if err != nil {
		return nil, err
	}
	base := statement.start + jskit.Length(statement.text[:start])
	for index := range inner {
		if inner[index].err != nil || inner[index].kind == "DoStmt" || inner[index].kind == "TransactionStmt" {
			return nil, nil
		}
		inner[index].start += base
		inner[index].inDo = true
	}
	return inner, nil
}

func expandDoStatements(statements []postgresStatement) ([]postgresStatement, error) {
	var expanded []postgresStatement
	from := 0
	for index, statement := range statements {
		if statement.kind != "DoStmt" {
			continue
		}
		inner, err := simpleDoStatements(statement)
		if err != nil {
			return nil, err
		}
		if len(inner) > 0 {
			expanded = append(expanded, statements[from:index]...)
			expanded = append(expanded, inner...)
			from = index + 1
		}
	}
	if from == 0 {
		return statements, nil
	}
	return append(expanded, statements[from:]...), nil
}
