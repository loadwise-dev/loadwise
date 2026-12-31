package migrations

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// SQL that only runs when a migration is rolled back. Code migrations are checked through their `up` function alone, and
// read as a forward migration a rollback looks like a drop of everything the migration adds.

// forwardSuffixes are the names of the forward script by the name of its rollback script.
var forwardSuffixes = map[string]string{"down": "up", "undo": "do"}

// isRollbackScript recognizes `001_users.down.sql`, but only next to its `001_users.up.sql`. The names of the folder are
// lower-cased.
func isRollbackScript(name string, folder map[string]bool) bool {
	stem, isSQL := strings.CutSuffix(strings.ToLower(name), ".sql")
	if !isSQL {
		return false
	}
	for rollback, forward := range forwardSuffixes {
		base, found := strings.CutSuffix(stem, rollback)
		if found && (base == "" || strings.ContainsRune("._-", rune(base[len(base)-1]))) && folder[base+forward+".sql"] {
			return true
		}
	}
	return false
}

// migrationSection is the header of a goose, sql-migrate or dbmate section.
var migrationSection = regexp.MustCompile(`(?im)^[\t ]*--[\t ]*(?:\+(?:goose|migrate)[\t ]+|migrate:)(up|down)\b`)

// appliedSQL is the text of a migration without its rollback sections, which are blanked so positions stay the same.
func appliedSQL(migration LoadedMigration) string {
	text := migration.checkedText()
	if migration.Framework != "sql" {
		return text
	}
	sections := migrationSection.FindAllStringSubmatchIndex(text, -1)
	if len(sections) == 0 {
		return text
	}
	var applied strings.Builder
	kept := 0
	for index, section := range sections {
		if !strings.EqualFold(text[section[2]:section[3]], "down") {
			continue
		}
		end := len(text)
		if index+1 < len(sections) {
			end = sections[index+1][0]
		}
		applied.WriteString(text[kept:section[0]])
		applied.WriteString(blankLines(text[section[0]:end]))
		kept = end
	}
	applied.WriteString(text[kept:])
	return applied.String()
}

// blankLines keeps only the line breaks of a text.
func blankLines(text string) string {
	return strings.Map(func(character rune) rune {
		if character == '\n' || character == '\r' {
			return character
		}
		return ' '
	}, text)
}
