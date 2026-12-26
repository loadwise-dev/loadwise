package files

// wildmatch is Git's wildmatch.c: shell globbing with `**`, bracket classes and backslash escapes, comparing bytes
// and folding ASCII case only.
type wildFlags uint8

const (
	wildPathname wildFlags = 1 << iota
	wildCasefold
)

const (
	wildNoMatch = iota
	wildMatch
	wildAbortAll
	wildAbortToStarStar
)

func wildmatch(pattern, text string, flags wildFlags) bool {
	return dowild(pattern, 0, text, 0, flags) == wildMatch
}

func isUpper(character byte) bool { return 'A' <= character && character <= 'Z' }
func isLower(character byte) bool { return 'a' <= character && character <= 'z' }
func isDigit(character byte) bool { return '0' <= character && character <= '9' }
func isAlpha(character byte) bool { return isUpper(character) || isLower(character) }

func toLower(character byte) byte {
	if isUpper(character) {
		return character + 'a' - 'A'
	}
	return character
}

func toUpper(character byte) byte {
	if isLower(character) {
		return character - 'a' + 'A'
	}
	return character
}

func isGlobSpecial(character byte) bool {
	return character == '*' || character == '?' || character == '[' || character == '\\'
}

// at is the C string read: past the end is the terminating NUL.
func at(text string, index int) byte {
	if index < len(text) {
		return text[index]
	}
	return 0
}

func dowild(pattern string, p int, text string, t int, flags wildFlags) int {
	for ; at(pattern, p) != 0; t, p = t+1, p+1 {
		patternChar := pattern[p]
		textChar := at(text, t)
		if textChar == 0 && patternChar != '*' {
			return wildAbortAll
		}
		if flags&wildCasefold != 0 {
			textChar, patternChar = toLower(textChar), toLower(patternChar)
		}
		switch patternChar {
		case '\\':
			// Git folds the escaped character's case only on the text side.
			p++
			patternChar = at(pattern, p)
			if textChar != patternChar {
				return wildNoMatch
			}
		default:
			if textChar != patternChar {
				return wildNoMatch
			}
		case '?':
			if flags&wildPathname != 0 && textChar == '/' {
				return wildNoMatch
			}
		case '*':
			return matchStar(pattern, p+1, text, t, flags)
		case '[':
			var set int
			p, set = matchBracket(pattern, p+1, textChar, flags)
			if set != wildMatch {
				return set
			}
		}
	}
	if t < len(text) {
		return wildNoMatch
	}
	return wildMatch
}

// matchStar matches what follows a `*`; p is just past it. A star decides the whole rest of the match.
func matchStar(pattern string, p int, text string, t int, flags wildFlags) int {
	p, matchSlash, matched := starRun(pattern, p, text, t, flags)
	if matched {
		return wildMatch
	}
	if at(pattern, p) == 0 {
		if !matchSlash && slashFrom(text, t) >= 0 {
			return wildNoMatch
		}
		return wildMatch
	}
	if !matchSlash && at(pattern, p) == '/' {
		slash := slashFrom(text, t)
		if slash < 0 {
			return wildNoMatch
		}
		// Both slashes are consumed.
		return dowild(pattern, p+1, text, slash+1, flags)
	}
	return matchAnywhere(pattern, p, text[t:], flags, matchSlash)
}

// starRun skips the other stars of a run. matched reports a `**/` that already matched by standing for nothing.
func starRun(pattern string, p int, text string, t int, flags wildFlags) (next int, matchSlash, matched bool) {
	if at(pattern, p) != '*' {
		return p, flags&wildPathname == 0, false
	}
	previous := p - 2
	for p++; at(pattern, p) == '*'; p++ {
	}
	if flags&wildPathname == 0 {
		return p, true, false
	}
	wholeSegment := (previous < 0 || pattern[previous] == '/') &&
		(at(pattern, p) == 0 || at(pattern, p) == '/' || (at(pattern, p) == '\\' && at(pattern, p+1) == '/'))
	if !wholeSegment {
		return p, false, false
	}
	matched = at(pattern, p) == '/' && dowild(pattern, p+1, text, t, flags) == wildMatch
	return p, true, matched
}

// slashFrom is the index of the first slash at or after start, or -1.
func slashFrom(text string, start int) int {
	for index := start; index < len(text); index++ {
		if text[index] == '/' {
			return index
		}
	}
	return -1
}

// matchAnywhere tries the rest of the pattern at each position a star can reach.
func matchAnywhere(pattern string, p int, text string, flags wildFlags, matchSlash bool) int {
	for t := 0; at(text, t) != 0; t++ {
		if matched := dowild(pattern, p, text, t, flags); matched != wildNoMatch {
			if !matchSlash || matched != wildAbortToStarStar {
				return matched
			}
		} else if !matchSlash && text[t] == '/' {
			return wildAbortToStarStar
		}
	}
	return wildAbortAll
}

// matchBracket matches one byte against a set; p is just past the `[`. It returns where the set closes.
func matchBracket(pattern string, p int, textChar byte, flags wildFlags) (end, result int) {
	patternChar := at(pattern, p)
	negated := patternChar == '!' || patternChar == '^'
	if negated {
		p++
	}
	var previousChar byte
	matched := false
	for {
		if at(pattern, p) == 0 {
			return p, wildAbortAll
		}
		var member, ok bool
		p, previousChar, member, ok = bracketItem(pattern, p, previousChar, textChar, flags)
		if !ok {
			return p, wildAbortAll
		}
		matched = matched || member
		p++
		if at(pattern, p) == ']' {
			break
		}
	}
	if matched == negated || (flags&wildPathname != 0 && textChar == '/') {
		return p, wildNoMatch
	}
	return p, wildMatch
}

// bracketItem reads the set member at p. It returns the member's last index, the byte a following `-` would
// start a range from, and whether textChar is in it; ok is false for a set that cannot be read.
func bracketItem(pattern string, p int, previousChar, textChar byte, flags wildFlags) (end int, last byte, member, ok bool) {
	patternChar := pattern[p]
	switch {
	case patternChar == '\\':
		p++
		patternChar = at(pattern, p)
		return p, patternChar, textChar == patternChar, patternChar != 0
	case patternChar == '-' && previousChar != 0 && at(pattern, p+1) != 0 && at(pattern, p+1) != ']':
		p++
		patternChar = at(pattern, p)
		if patternChar == '\\' {
			p++
			patternChar = at(pattern, p)
			if patternChar == 0 {
				return p, 0, false, false
			}
		}
		return p, 0, inRange(textChar, previousChar, patternChar, flags), true
	case patternChar == '[' && at(pattern, p+1) == ':':
		return classItem(pattern, p, textChar, flags)
	default:
		return p, patternChar, textChar == patternChar, true
	}
}

func inRange(textChar, low, high byte, flags wildFlags) bool {
	if textChar <= high && textChar >= low {
		return true
	}
	if flags&wildCasefold == 0 || !isLower(textChar) {
		return false
	}
	upper := toUpper(textChar)
	return upper <= high && upper >= low
}

// classItem is bracketItem for a `[:`, at p.
func classItem(pattern string, p int, textChar byte, flags wildFlags) (end int, last byte, member, ok bool) {
	start := p + 2
	for end = start; at(pattern, end) != 0 && at(pattern, end) != ']'; end++ {
	}
	if at(pattern, end) == 0 {
		return end, 0, false, false
	}
	length := end - start - 1
	if length < 0 || pattern[end-1] != ':' {
		// No ":]": a plain '[' in the set.
		return p, '[', textChar == '[', true
	}
	member, ok = characterClass(pattern[start:start+length], textChar, flags)
	return end, 0, member, ok
}

// characterClass matches a `[:name:]` class; ok is false for an unknown name.
func characterClass(name string, character byte, flags wildFlags) (matched, ok bool) {
	switch name {
	case "alnum":
		return isAlpha(character) || isDigit(character), true
	case "alpha":
		return isAlpha(character), true
	case "blank":
		return character == ' ' || character == '\t', true
	case "cntrl":
		return character < 0x20 || character == 0x7f, true
	case "digit":
		return isDigit(character), true
	case "graph":
		return character > 0x20 && character < 0x7f, true
	case "lower":
		return isLower(character) || (flags&wildCasefold != 0 && isUpper(character)), true
	case "print":
		return character >= 0x20 && character < 0x7f, true
	case "punct":
		return character > 0x20 && character < 0x7f && !isAlpha(character) && !isDigit(character), true
	case "space":
		return character == ' ' || (character >= '\t' && character <= '\r'), true
	case "upper":
		return isUpper(character) || (flags&wildCasefold != 0 && isLower(character)), true
	case "xdigit":
		return isDigit(character) || ('a' <= toLower(character) && toLower(character) <= 'f'), true
	}
	return false, false
}
