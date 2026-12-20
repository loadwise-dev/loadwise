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
			var matchSlash bool
			p++
			if at(pattern, p) == '*' {
				previous := p - 2
				for p++; at(pattern, p) == '*'; p++ {
				}
				switch {
				case flags&wildPathname == 0:
					matchSlash = true
				case (previous < 0 || pattern[previous] == '/') &&
					(at(pattern, p) == 0 || at(pattern, p) == '/' || (at(pattern, p) == '\\' && at(pattern, p+1) == '/')):
					if at(pattern, p) == '/' && dowild(pattern, p+1, text, t, flags) == wildMatch {
						return wildMatch
					}
					matchSlash = true
				default:
					matchSlash = false
				}
			} else {
				matchSlash = flags&wildPathname == 0
			}
			if at(pattern, p) == 0 {
				if !matchSlash {
					for index := t; index < len(text); index++ {
						if text[index] == '/' {
							return wildNoMatch
						}
					}
				}
				return wildMatch
			} else if !matchSlash && at(pattern, p) == '/' {
				slash := -1
				for index := t; index < len(text); index++ {
					if text[index] == '/' {
						slash = index
						break
					}
				}
				if slash < 0 {
					return wildNoMatch
				}
				t = slash
				// The slash is consumed by the loop.
				continue
			}
			for {
				if textChar == 0 {
					break
				}
				if matched := dowild(pattern, p, text, t, flags); matched != wildNoMatch {
					if !matchSlash || matched != wildAbortToStarStar {
						return matched
					}
				} else if !matchSlash && textChar == '/' {
					return wildAbortToStarStar
				}
				t++
				textChar = at(text, t)
			}
			return wildAbortAll
		case '[':
			p++
			patternChar = at(pattern, p)
			if patternChar == '^' {
				patternChar = '!'
			}
			negated := patternChar == '!'
			if negated {
				p++
				patternChar = at(pattern, p)
			}
			var previousChar byte
			matched := false
			for {
				if patternChar == 0 {
					return wildAbortAll
				}
				switch {
				case patternChar == '\\':
					p++
					patternChar = at(pattern, p)
					if patternChar == 0 {
						return wildAbortAll
					}
					if textChar == patternChar {
						matched = true
					}
				case patternChar == '-' && previousChar != 0 && at(pattern, p+1) != 0 && at(pattern, p+1) != ']':
					p++
					patternChar = at(pattern, p)
					if patternChar == '\\' {
						p++
						patternChar = at(pattern, p)
						if patternChar == 0 {
							return wildAbortAll
						}
					}
					if textChar <= patternChar && textChar >= previousChar {
						matched = true
					} else if flags&wildCasefold != 0 && isLower(textChar) {
						upper := toUpper(textChar)
						if upper <= patternChar && upper >= previousChar {
							matched = true
						}
					}
					patternChar = 0
				case patternChar == '[' && at(pattern, p+1) == ':':
					p += 2
					start := p
					for ; at(pattern, p) != 0 && at(pattern, p) != ']'; p++ {
					}
					patternChar = at(pattern, p)
					if patternChar == 0 {
						return wildAbortAll
					}
					length := p - start - 1
					if length < 0 || pattern[p-1] != ':' {
						// No ":]": a plain '[' in the set.
						p = start - 2
						patternChar = '['
						if textChar == patternChar {
							matched = true
						}
						break
					}
					class, ok := characterClass(pattern[start:start+length], textChar, flags)
					if !ok {
						return wildAbortAll
					}
					if class {
						matched = true
					}
					patternChar = 0
				default:
					if textChar == patternChar {
						matched = true
					}
				}
				previousChar = patternChar
				p++
				patternChar = at(pattern, p)
				if patternChar == ']' {
					break
				}
			}
			if matched == negated || (flags&wildPathname != 0 && textChar == '/') {
				return wildNoMatch
			}
		}
	}
	if t < len(text) {
		return wildNoMatch
	}
	return wildMatch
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
