package ormprisma

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// doubtSameTable explains why two indexes grouped by their bare table name may never share a table, or returns "".
func doubtSameTable(index, covering comparableIndex, dialect string) string {
	sameName := index.table == covering.table && index.searchPath == covering.searchPath
	if !sameName && inOtherSchema(ownedTable(index), ownedTable(covering), dialect) {
		return "The two index declarations do not name the same schema for this table, so they may belong to different tables."
	}
	if index.file != covering.file && (index.unprovenEngine || covering.unprovenEngine) {
		return "A script's name suggests that it is for one of several database engines, so the two indexes may never exist together."
	}
	return ""
}

func inOtherSchema(first, second, dialect string) bool {
	firstDatabase, firstSchema := tableOwner(first, dialect)
	secondDatabase, secondSchema := tableOwner(second, dialect)
	return firstSchema != secondSchema || firstDatabase != "" && secondDatabase != "" && firstDatabase != secondDatabase
}

// tableOwner reads the database and the schema in front of a table's name. The default schema is often left out, so
// naming it is the same as naming none.
func tableOwner(table, dialect string) (database, owner string) {
	parts := nameParts(table)
	if len(parts) > 2 {
		database = bareName(parts[len(parts)-3])
	}
	if len(parts) > 1 {
		owner = bareName(parts[len(parts)-2])
	}
	if isDefaultSchema(owner, dialect) {
		owner = ""
	}
	return database, owner
}

func bareName(part string) string {
	return strings.ToLower(strings.Trim(part, "\"`[]"))
}

func isDefaultSchema(owner, dialect string) bool {
	return owner == "public" || owner == "dbo" || owner == "main" && dialect == "sqlite"
}

// A quoted part of a name can hold a dot. SQL Server leaves the default schema empty, as in `shop..items`.
var namePart = regexp.MustCompile("\\[[^\\]]*\\]|\"[^\"]*\"|`[^`]*`|[^.]+")

func nameParts(name string) []string {
	return namePart.FindAllString(strings.ReplaceAll(name, "..", ".dbo."), -1)
}

// A SET inside a function's definition has no semicolon in front of it and changes nothing for later statements. In a
// migration written in code, the template literal of a query starts a statement as well.
var searchPathChange = regexp.MustCompile("(?i)(?:^|[;`])(?:\\s|--[^\\n]*\\n|/\\*(?:[^*]|\\*+[^*/])*\\*+/)*" +
	"(?:RESET\\s+search_path|SET\\s+(?:(?:SESSION|LOCAL)\\s+)?search_path\\s*(?:TO|=)\\s*([^,;`]*))")

// pathChange is the schema that a script selects for the statements after an offset.
type pathChange struct {
	at         int
	searchPath string
}

func searchPathChanges(script string) []pathChange {
	if !strings.Contains(script, "search_path") && !strings.Contains(script, "SEARCH_PATH") {
		return nil
	}
	var changes []pathChange
	read, offset := 0, 0
	for _, match := range searchPathChange.FindAllStringSubmatchIndex(script, -1) {
		offset += tsx.UTF16Len(script[read:match[1]])
		read = match[1]
		selected := ""
		if match[2] >= 0 {
			selected = strings.Trim(strings.TrimSpace(script[match[2]:match[3]]), "'")
		}
		if bare := bareName(selected); bare == "" || bare == "$user" || bare == "default" {
			selected = ""
		}
		changes = append(changes, pathChange{offset, selected})
	}
	return changes
}

// searchPathAt is the schema of a table without one at an offset of the script, or "".
func searchPathAt(changes []pathChange, offset int) string {
	next, _ := slices.BinarySearchFunc(changes, offset, func(change pathChange, at int) int { return change.at - at })
	if next == 0 {
		return ""
	}
	return changes[next-1].searchPath
}

// ownedTable is the index's table with the schema of the search path, unless it names one itself.
func ownedTable(index comparableIndex) string {
	if index.searchPath == "" || len(nameParts(index.table)) > 1 {
		return index.table
	}
	return index.searchPath + "." + index.table
}
