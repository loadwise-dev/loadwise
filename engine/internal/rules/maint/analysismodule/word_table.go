package analysismodule

import "math/bits"

const maxWordLength = 63

func isSearchable(word string) bool { return word != "" && len(word) <= maxWordLength }

// wordFilterBits has room for thousands of words before a word that is not one of them often passes the test.
const wordFilterBits = 1 << 14

// wordTable finds the words that the searches look for, in one walk over a text.
type wordTable struct {
	words map[string]bool
	// filter has a bit for some letters and the length of each word. Nearly every other word fails that test, which is
	// much cheaper than a look in the map.
	filter [wordFilterBits / 64]uint64
}

func newWordTable(mentions map[string][]*mentionCandidate, names map[string]*soughtName) *wordTable {
	table := &wordTable{words: make(map[string]bool, len(mentions)+len(names))}
	for word := range mentions {
		table.add(word)
	}
	for name := range names {
		table.add(name)
	}
	return table
}

func (table *wordTable) add(word string) {
	table.words[word] = true
	bit := wordFilterBit(word)
	table.filter[bit/64] |= 1 << (bit % 64)
}

func wordFilterBit(word string) uint32 {
	const spread = 0x9E3779B1
	letters := uint32(word[0])<<24 | uint32(word[len(word)/2])<<16 | uint32(word[len(word)-1])<<8 | uint32(len(word))
	return letters * spread >> (32 - bits.TrailingZeros32(wordFilterBits))
}

// placesIn are the words of the table in the text.
func (table *wordTable) placesIn(text string) []placeToCheck {
	var places []placeToCheck
	for position := 0; position < len(text); position++ {
		if !wordBytes[text[position]] {
			continue
		}
		start := position
		for position++; position < len(text) && wordBytes[text[position]]; position++ {
		}
		if position-start > maxWordLength {
			continue
		}
		word := text[start:position]
		bit := wordFilterBit(word)
		if table.filter[bit/64]&(1<<(bit%64)) != 0 && table.words[word] {
			places = append(places, placeToCheck{kind: wordPlace, start: start, end: position})
		}
	}
	return places
}
