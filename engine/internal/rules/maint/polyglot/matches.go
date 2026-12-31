package polyglot

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// ast-grep repeats the enclosing function in the lines, metaVariables and labels of every match, so a parameter costs
// several times its function's size and 400 Go files can produce 250 MB. Only the few fields of match are decoded;
// the rest is skipped without unescaping it.

// readMatches passes each match line of an ast-grep JSON stream to record. After the first error it only drains the
// stream, so that the process can end.
func readMatches(stream io.Reader, record func(parsed *match) error) error {
	return readMatchLines(stream, func(parsed *match, _ []byte) error { return record(parsed) })
}

// readMatchLines is readMatches with the line each match was decoded from, which record must not keep.
func readMatchLines(stream io.Reader, record func(parsed *match, line []byte) error) error {
	reader := bufio.NewReaderSize(stream, 1<<20)
	var long []byte
	var failure error
	for {
		line, readErr := reader.ReadSlice('\n')
		if readErr == bufio.ErrBufferFull {
			long = append(long, line...)
			continue
		}
		if len(long) > 0 {
			long = append(long, line...)
			line = long
		}
		// Some launchers print warnings on stdout. Ignore those, but never silently discard a truncated match.
		if failure == nil && isMatchLine(line) {
			failure = recordMatchLine(line, record)
		}
		long = long[:0]
		if readErr != nil {
			// Any other error than the end of the stream means that matches may be missing.
			if failure == nil && readErr != io.EOF {
				failure = readErr
			}
			return failure
		}
	}
}

func recordMatchLine(line []byte, record func(parsed *match, line []byte) error) error {
	parsed, ok := decodeMatch(line)
	if ok {
		return record(parsed, line)
	}
	if json.Valid(line) {
		return errors.New("ast-grep returned an incomplete match.")
	}
	return errors.New("ast-grep returned malformed match JSON.")
}

// isMatchLine is `line.trimStart().startsWith('{')`.
func isMatchLine(line []byte) bool {
	if len(line) > 0 && line[0] == '{' {
		return true
	}
	brace := bytes.IndexByte(line, '{')
	return brace > 0 && jskit.TrimStart(string(line[:brace])) == ""
}

// decodeMatch rejects malformed lines and matches without an identity or a usable source position.
func decodeMatch(line []byte) (*match, bool) {
	parsed := &match{}
	at := skipSpace(line, bytes.IndexByte(line, '{')+1)
	for at < len(line) && line[at] != '}' {
		keyEnd := skipValue(line, at)
		if line[at] != '"' || keyEnd < 0 {
			return nil, false
		}
		key := line[at+1 : keyEnd-1]
		at = skipSpace(line, keyEnd)
		if at >= len(line) || line[at] != ':' {
			return nil, false
		}
		at = skipSpace(line, at+1)
		end := skipValue(line, at)
		if end < 0 {
			return nil, false
		}
		var target any
		switch string(key) {
		case "text":
			target = &parsed.Text
		case "range":
			// Zero is a valid coordinate. Preserve a sentinel for missing or null values.
			parsed.Range.Start = &position{Line: -1, Column: -1}
			target = &parsed.Range
		case "file":
			target = &parsed.File
		case "language":
			target = &parsed.Language
		case "ruleId":
			target = &parsed.RuleID
		case "message":
			target = &parsed.Message
		}
		if target != nil && json.Unmarshal(line[at:end], target) != nil {
			return nil, false
		}
		at = skipSpace(line, end)
		if at < len(line) && line[at] == ',' {
			at = skipSpace(line, at+1)
			if at < len(line) && line[at] == '}' {
				return nil, false
			}
		} else if at >= len(line) || line[at] != '}' {
			return nil, false
		}
	}
	if at >= len(line) || skipSpace(line, at+1) != len(line) || parsed.File == "" || parsed.RuleID == "" {
		return nil, false
	}
	if start := parsed.Range.Start; start == nil || start.Line < 0 || start.Column < 0 {
		return nil, false
	}
	return parsed, true
}

func skipSpace(line []byte, at int) int {
	for at < len(line) && (line[at] == ' ' || line[at] == '\t' || line[at] == '\n' || line[at] == '\r') {
		at++
	}
	return at
}

// skipValue is the offset after the JSON value at `at`, or -1 when the line ends inside it.
func skipValue(line []byte, at int) int {
	depth := 0
	for at < len(line) {
		switch line[at] {
		case '"':
			at = skipString(line, at)
			if at < 0 || depth == 0 {
				return at
			}
			continue
		case '{', '[':
			depth++
		case '}', ']':
			if depth == 0 {
				return at
			}
			depth--
			if depth == 0 {
				return at + 1
			}
		case ',', ' ', '\t', '\r', '\n':
			if depth == 0 {
				return at
			}
		}
		at++
	}
	return -1
}

// skipString is the offset after the string that opens at `at`, or -1 when it never closes.
func skipString(line []byte, at int) int {
	for at++; at < len(line); at++ {
		quote := bytes.IndexByte(line[at:], '"')
		if quote < 0 {
			return -1
		}
		start := at
		at += quote
		backslashes := 0
		for at-backslashes > start && line[at-backslashes-1] == '\\' {
			backslashes++
		}
		if backslashes%2 == 0 {
			return at + 1
		}
	}
	return -1
}
