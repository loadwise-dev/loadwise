package scopedrizzle

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

// commentFreePrefixes answers, for rising offsets, whether `sql.slice(0, offset).replace(sqlComment, ”)` ends with
// the word SET (`/\bSET\s*$/i`), reading the text once: removing the comments from every prefix is quadratic.
type commentFreePrefixes struct {
	sql      string
	comments []*jsre.Match
	// done is sql[:read] without its comments.
	done strings.Builder
	read int
	// inside is a block comment an offset fell in, up to insideRead, without its line comments: the prefix does not
	// close that block, so only those are comments in it.
	inside                  strings.Builder
	insideStart, insideRead int
}

func newCommentFreePrefixes(sql string) *commentFreePrefixes {
	return &commentFreePrefixes{
		sql:         sql,
		comments:    sqlComment.All(jsre.Unclosable(sql, jsre.BlockComment('_'))),
		insideStart: -1,
	}
}

func (p *commentFreePrefixes) endWithSet(offset int) bool {
	for len(p.comments) > 0 && p.comments[0].End() <= offset {
		comment := p.comments[0]
		p.done.WriteString(p.sql[p.read:comment.Index])
		p.read = comment.End()
		p.comments = p.comments[1:]
	}
	if len(p.comments) == 0 || p.comments[0].Index >= offset {
		return endsWithSetWord(p.done.String(), p.sql[p.read:offset])
	}
	start := p.comments[0].Index
	gap := p.sql[p.read:start]
	if !strings.HasPrefix(p.sql[start:], "/*") {
		return endsWithSetWord(p.done.String(), gap)
	}
	if p.insideStart != start {
		p.insideStart, p.insideRead = start, start
		p.inside.Reset()
	}
	p.readInside(offset)
	return endsWithSetWord(p.done.String(), gap, p.inside.String())
}

// readInside extends inside to the offset. A line comment that reaches the offset is cut there, so it is left to be
// read again for the next offset.
func (p *commentFreePrefixes) readInside(offset int) {
	for p.insideRead < offset {
		rest := p.sql[p.insideRead:offset]
		if rest[0] != '#' && !strings.HasPrefix(rest, "--") {
			p.inside.WriteByte(rest[0])
			p.insideRead++
			continue
		}
		lineEnd := strings.IndexByte(rest, '\n')
		if lineEnd < 0 {
			return
		}
		p.insideRead += lineEnd
	}
}

// endsWithSetWord reads the segments, joined, from their end.
func endsWithSetWord(segments ...string) bool {
	const word = "set"
	tail := ""
	for index := len(segments) - 1; index >= 0 && len(tail) <= len(word); index-- {
		segment := segments[index]
		if tail == "" {
			segment = jskit.TrimEnd(segment)
		}
		// Enough bytes for the word and the one before it.
		tail = segment[max(0, len(segment)-len(word)-1):] + tail
	}
	start := len(tail) - len(word)
	return start >= 0 && strings.EqualFold(tail[start:], word) && (start == 0 || !isASCIIWordByte(tail[start-1]))
}

func isASCIIWordByte(character byte) bool {
	return character == '_' || character >= '0' && character <= '9' || character >= 'a' && character <= 'z' ||
		character >= 'A' && character <= 'Z'
}
