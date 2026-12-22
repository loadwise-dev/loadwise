package maint

import "strings"

// noFile is the owner a run does not have yet.
const noFile = -1

// runOwners are the first two application files that hold a run, in listing order. A lookup leaves out one file at
// most, so two are enough.
type runOwners struct{ first, second int }

// outside reports whether a file other than excluded, listed before limit, holds the run.
func (owners runOwners) outside(excluded int, limit int) bool {
	if owners.first != excluded {
		return owners.first < limit
	}
	return owners.second != noFile && owners.second < limit
}

// identifierSearch answers "does another application file contain this name" without searching every file once per
// name. A plain name can only occur inside one maximal run of identifier characters, so the distinct runs of the files
// answer it exactly. Files are read in listing order, and no further than the first one that names what is asked.
type identifierSearch struct {
	indexed    int   // files[:indexed] are read
	unreadable []int // positions of the files among them that could not be read
	owners     map[string]runOwners
	// runs is every distinct run, one per line: far smaller than the sources, so a partial name is found quickly.
	runs strings.Builder
}

// find is strings.Contains over every file but current, in listing order. failed is a file that could not be read
// before any match. name must be made of identifier characters only.
func (search *identifierSearch) find(files []applicationFile, current string, name string, read func(file applicationFile) (string, bool)) (used bool, failed bool) {
	excluded := noFile
	for position, entry := range files[:search.indexed] {
		if entry.absolute == current {
			excluded = position
			break
		}
	}
	limit := len(files)
	for _, position := range search.unreadable {
		if position != excluded {
			limit = position
			break
		}
	}
	if search.holds(name, excluded, limit) {
		return true, false
	}
	if limit < len(files) {
		return false, true
	}
	for search.indexed < len(files) {
		position := search.indexed
		entry := files[position]
		text, ok := read(entry)
		search.indexed++
		if !ok {
			search.unreadable = append(search.unreadable, position)
			if entry.absolute != current {
				return false, true
			}
			continue
		}
		search.add(position, text)
		if entry.absolute != current && strings.Contains(text, name) {
			return true, false
		}
	}
	return false, false
}

// holds reports whether an indexed file other than excluded, listed before limit, contains name.
func (search *identifierSearch) holds(name string, excluded int, limit int) bool {
	if owners, ok := search.owners[name]; ok && owners.outside(excluded, limit) {
		return true
	}
	runs := search.runs.String()
	for from := 0; from < len(runs); {
		found := strings.Index(runs[from:], name)
		if found < 0 {
			return false
		}
		found += from
		start := strings.LastIndexByte(runs[:found], '\n') + 1
		end := found + strings.IndexByte(runs[found:], '\n')
		if search.owners[runs[start:end]].outside(excluded, limit) {
			return true
		}
		from = end + 1
	}
	return false
}

// identifierBytes marks the bytes of /[\w$\u0080-\uffff]/ in UTF-8 text: every byte of a character from U+0080 up
// is itself 0x80 or above.
var identifierBytes = func() (table [256]bool) {
	for value := range table {
		character := byte(value)
		table[value] = character >= 0x80 || character == '$' || character == '_' ||
			(character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9')
	}
	return table
}()

// add records the runs of the file at position.
func (search *identifierSearch) add(position int, text string) {
	if search.owners == nil {
		search.owners = map[string]runOwners{}
	}
	for offset := 0; offset < len(text); offset++ {
		if !identifierBytes[text[offset]] {
			continue
		}
		start := offset
		for offset < len(text) && identifierBytes[text[offset]] {
			offset++
		}
		search.addRun(position, text[start:offset])
	}
}

func (search *identifierSearch) addRun(position int, run string) {
	owners, known := search.owners[run]
	switch {
	case !known:
		// A copy, so that the index does not keep the file's text alive.
		search.owners[strings.Clone(run)] = runOwners{first: position, second: noFile}
		search.runs.WriteString(run)
		search.runs.WriteByte('\n')
	case owners.second == noFile && owners.first != position:
		owners.second = position
		search.owners[run] = owners
	}
}
