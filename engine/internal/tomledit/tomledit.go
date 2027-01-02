// Package tomledit does text-level editing of one `[mcp_servers.<name>]` table in a Codex `config.toml`. The scan
// understands multi-line strings, so a bracket line inside one is never taken for a table header.
package tomledit

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// Entry is one `key = value` of a table; Value is a string or a []string.
type Entry struct {
	Key   string
	Value any
}

// value writes a value; JSON string escapes are valid in TOML basic strings.
func value(item any) string {
	if list, ok := item.([]string); ok {
		written := make([]string, len(list))
		for index, element := range list {
			written[index] = jskit.JSONStringify(element)
		}
		return "[" + strings.Join(written, ", ") + "]"
	}
	return jskit.JSONStringify(item)
}

// Block is the table of serverName with the entries. An empty header means `[mcp_servers.<serverName>]`.
func Block(entries []Entry, serverName, header string) string {
	if header == "" {
		header = "[mcp_servers." + serverName + "]"
	}
	lines := []string{header}
	for _, entry := range entries {
		lines = append(lines, assignment(entry))
	}
	return strings.Join(lines, "\n") + "\n"
}

// Updated is the text of a table with the entries set: other keys, comments and the header stay as they are.
func Updated(table string, entries []Entry) string {
	lines := Lines(table)
	if len(lines) == 0 {
		return table
	}
	prefix := table[:lines[0].Start]
	statements := []string{}
	written := map[string]bool{}
	// Missing entries go below the last one already there, or below the header.
	missingAt := 1
	for start := 0; start < len(lines); {
		end := start + 1
		for end < len(lines) && !lines[end].StartsStatement {
			end++
		}
		text := table[lines[start].Start:lines[end-1].End]
		key := statementKey(text)
		index := slices.IndexFunc(entries, func(entry Entry) bool { return entry.Key == key })
		if index >= 0 && !written[key] {
			text = assignment(entries[index]) + lines[end-1].Comment + "\n"
			written[key] = true
			missingAt = len(statements) + 1
		}
		statements = append(statements, WithoutTrailingLineFeeds(text)+"\n")
		start = end
	}
	missing := []string{}
	for _, entry := range entries {
		if !written[entry.Key] {
			missing = append(missing, assignment(entry)+"\n")
		}
	}
	return prefix + WithoutTrailingLineFeeds(strings.Join(slices.Insert(statements, missingAt, missing...), "")) + "\n"
}

// statementKey is the plain or quoted key a statement sets; "" for a comment, a header or a dotted key.
func statementKey(statement string) string {
	match := plainKey.FindStringSubmatch(statement)
	if match == nil {
		return ""
	}
	if match[2] != "" {
		// An escaped basic key such as "comm\u0061nd" already defines command.
		key, err := strconv.Unquote(match[2])
		if err != nil {
			return ""
		}
		return key
	}
	return match[1] + match[3]
}

func assignment(entry Entry) string { return entry.Key + " = " + value(entry.Value) }

// Line is one line of the file, with its line feed. Comment is the comment that ends it, with the space before.
type Line struct {
	Text, Comment   string
	Start, End      int
	StartsStatement bool
}

// Table is the text range of a table, and its header line without trailing space. Comments after its last statement
// are outside it, since they usually describe the table that follows.
type Table struct {
	Start, End int
	Header     string
}

type scanState struct {
	delimiter  string
	arrayDepth int
}

// afterClosingQuotes: a closing run may include one or two quotes belonging to the string.
func afterClosingQuotes(line string, start int) int {
	index := start + 3
	for index < len(line) && line[index] == line[start] {
		index++
	}
	return index
}

// scanLine updates the state and returns where the line's comment starts, or its length without one.
func scanLine(line string, state *scanState) int {
	for index := 0; index < len(line); {
		if state.delimiter != "" {
			switch {
			case state.delimiter == `"""` && line[index] == '\\':
				index += 2
			case strings.HasPrefix(line[index:], state.delimiter):
				index = afterClosingQuotes(line, index)
				state.delimiter = ""
			default:
				index++
			}
			continue
		}
		character := line[index]
		if character == '#' {
			return index
		}
		switch {
		case strings.HasPrefix(line[index:], `"""`) || strings.HasPrefix(line[index:], "'''"):
			state.delimiter = line[index : index+3]
			index += 3
		case character == '"' || character == '\'':
			index++
			for index < len(line) && line[index] != character {
				if character == '"' && line[index] == '\\' {
					index += 2
				} else {
					index++
				}
			}
			index++
		default:
			if character == '[' {
				state.arrayDepth++
			}
			if character == ']' && state.arrayDepth > 0 {
				state.arrayDepth--
			}
			index++
		}
	}
	return len(line)
}

// Lines splits the text and notes which lines begin a statement.
func Lines(text string) []Line {
	lines := []Line{}
	state := scanState{}
	// Keep the file marker outside the first table so replacing or removing it preserves the marker.
	const byteOrderMark = "\ufeff"
	start := 0
	if strings.HasPrefix(text, byteOrderMark) {
		start = len(byteOrderMark)
	}
	for start < len(text) {
		end := len(text)
		if newline := strings.IndexByte(text[start:], '\n'); newline >= 0 {
			end = start + newline + 1
		}
		line := Line{Text: text[start:end], Start: start, End: end,
			StartsStatement: state.delimiter == "" && state.arrayDepth == 0}
		statement := strings.TrimRight(line.Text[:scanLine(line.Text, &state)], " \t")
		line.Comment = strings.TrimRight(line.Text[len(statement):], "\r\n")
		lines = append(lines, line)
		start = end
	}
	return lines
}

var (
	anyTableStart = regexp.MustCompile(`^[ \t]*\[`)
	plainKey      = regexp.MustCompile(`^[ \t]*(?:([A-Za-z0-9_-]+)|("(?:[^"\\\r\n]|\\.)*")|'([^'\r\n]*)')[ \t]*=`)
	tableHeader   = regexp.MustCompile(`^[ \t]*\[\[?`)
	quotedKey     = regexp.MustCompile(`^[ \t]*(?:\[\[?[ \t]*)?"([^"\r\n]*)"[ \t]*[.=\]]`)
	asciiEscape   = regexp.MustCompile(`\\(?:u00|U000000|x)([0-9a-fA-F]{2})`)
	// `mcp_servers = { ... }` or `mcp_servers.other = ...` before the first table: a `[mcp_servers.*]` header would clash.
	topLevelServersKey = regexp.MustCompile(`^[ \t]*(?:mcp_servers|"mcp_servers"|'mcp_servers')[ \t]*[.=]`)
	// A header whose first key, or the key under `mcp_servers`, is a quoted string with an escape such as
	// `"load\u0077ise"`.
	escapedHeaderKey = regexp.MustCompile(
		`^[ \t]*\[\[?[ \t]*(?:"[^"\\\n]*\\[^"\n]*"[ \t]*\.|(?:mcp_servers|"mcp_servers"|'mcp_servers')[ \t]*\.[ \t]*"[^"\\\n]*\\)`)
	serversHeader = jsre.MustCompile(`^\s*\[\[?\s*(?:mcp_servers|"mcp_servers"|'mcp_servers')\s*(.*)`, "")
	ownSubTable   = jsre.MustCompile(`^\.\s*(?:loadwise|"loadwise"|'loadwise')\s*[.\]]`, "")
	ownKey        = jsre.MustCompile(`^\s*(?:(?:loadwise|"loadwise"|'loadwise')\s*[.=]|"[^"\\]*\\)`, "")
)

// OwnTable is the `[mcp_servers.<serverName>]` table: from its header to the next table header, ignoring bracket lines
// that are part of a multi-line string or array. It is nil when the file has none.
func OwnTable(lines []Line, serverName string) *Table {
	header := jsre.MustCompile(`^[ \t]*\[mcp_servers\.`+regexp.QuoteMeta(serverName)+`\][ \t]*(?:#[^\r\n]*)?\r?\n?$`, "")
	for index, line := range lines {
		if !line.StartsStatement || !header.Test(line.Text) {
			continue
		}
		following := lines[index+1:]
		if next := slices.IndexFunc(following, startsTable); next >= 0 {
			following = following[:next]
		}
		return &Table{Start: line.Start, End: endOfTable(line, following), Header: jskit.TrimEnd(line.Text)}
	}
	return nil
}

func startsTable(line Line) bool { return line.StartsStatement && anyTableStart.MatchString(line.Text) }

// endOfTable is the end of the last line of the body, or where the comments below its last statement start.
func endOfTable(header Line, body []Line) int {
	end := header.End
	if len(body) > 0 {
		end = body[len(body)-1].End
	}
	for _, line := range slices.Backward(body) {
		text := jskit.Trim(line.Text)
		if !line.StartsStatement || text != "" && !strings.HasPrefix(text, "#") {
			break
		}
		if text != "" {
			end = line.Start
		}
	}
	return end
}

// escapedServersRoot: only ASCII escapes can spell mcp_servers. Other keys and all values are left alone.
func escapedServersRoot(line string) bool {
	match := quotedKey.FindStringSubmatch(line)
	if match == nil || !strings.Contains(match[1], `\`) {
		return false
	}
	name := asciiEscape.ReplaceAllStringFunc(match[1], func(escape string) string {
		code, err := strconv.ParseUint(escape[len(escape)-2:], 16, 8)
		if err != nil {
			return escape
		}
		return string(rune(code))
	})
	return name == "mcp_servers"
}

// HasUneditableServers: the file defines `mcp_servers` in a way a plain `[mcp_servers.<name>]` table cannot safely be
// added to or found in, so the caller leaves the file unchanged.
func HasUneditableServers(lines []Line, owned *Table) bool {
	inTable, inServers := false, false
	for _, line := range lines {
		if !line.StartsStatement {
			continue
		}
		header := tableHeader.MatchString(line.Text)
		if (!inTable || header) && escapedServersRoot(line.Text) {
			return true
		}
		switch {
		case header:
			inTable = true
			if escapedHeaderKey.MatchString(line.Text) {
				return true
			}
			rest, servers := "", false
			if match := serversHeader.Exec(line.Text); match != nil {
				rest, _ = match.Group(1)
				servers = true
			}
			inServers = servers && strings.HasPrefix(rest, "]")
			if servers && (owned == nil || line.Start != owned.Start) && ownSubTable.Test(rest) {
				return true
			}
		case inServers && ownKey.Test(line.Text):
			return true
		case !inTable && topLevelServersKey.MatchString(line.Text):
			return true
		}
	}
	return false
}

// WithTable puts block where table is, or appends it; an empty block removes the table.
func WithTable(text string, table *Table, block string) string {
	if table == nil {
		separator := ""
		if jskit.Trim(text) != "" {
			separator = "\n\n"
		}
		return WithoutTrailingLineFeeds(text) + separator + block
	}
	rest := text[table.End:]
	// Removing the last table also drops the blank line above it.
	prefix := text[:table.Start]
	if block == "" && rest == "" && strings.HasSuffix(prefix, "\n\n") {
		prefix = WithoutTrailingLineFeeds(prefix) + "\n"
	}
	if block != "" && rest != "" {
		block += "\n"
	}
	return prefix + block + rest
}

// WithoutTrailingLineFeeds drops the line feeds at the end; a CR belongs to one only when paired with it.
func WithoutTrailingLineFeeds(text string) string {
	for strings.HasSuffix(text, "\n") {
		text = strings.TrimSuffix(text[:len(text)-1], "\r")
	}
	return text
}
