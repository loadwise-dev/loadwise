package tui

// The grapheme clusters Intl.Segmenter finds (UAX #29, extended), over the tables generated from Node.

import (
	"sort"
	"unicode/utf8"
)

type unicodeRange struct {
	low, high rune
	value     uint16
}

// Break classes: the low four bits of a range's value. Keep in step with the table generator.
const (
	classOther uint16 = iota
	classCR
	classLF
	classControl
	classExtend
	classZWJ
	classRI
	classPrepend
	classSpacingMark
	classL
	classV
	classT
	classLV
	classLVT
	classMask uint16 = 0xF
)

const (
	bitPictographic uint16 = 1 << (iota + 4)
	bitConsonant
	bitLinker
	bitIndicExtend
	flagMark
	flagIgnorable
	flagFormat
	flagEmojiPresentation
	flagEmoji
)

func unicodeValue(character rune) uint16 {
	if character >= 0x20 && character < 0x7F {
		if character == '#' || character == '*' || (character >= '0' && character <= '9') {
			return flagEmoji
		}
		return 0
	}
	index := sort.Search(len(unicodeRanges), func(index int) bool { return unicodeRanges[index].high >= character })
	if index < len(unicodeRanges) && unicodeRanges[index].low <= character {
		return unicodeRanges[index].value
	}
	return 0
}

// nextCluster is the byte length of the grapheme cluster text starts with.
func nextCluster(text string) int {
	character, size := utf8.DecodeRuneInString(text)
	previous := unicodeValue(character)
	// pictograph is 1 after ExtPict Extend*, 2 after its ZWJ; conjunct 1 after a consonant, 2 once a linker followed.
	pictograph, conjunct, regionals := 0, 0, 0
	if previous&bitPictographic != 0 {
		pictograph = 1
	}
	if previous&bitConsonant != 0 {
		conjunct = 1
	}
	if previous&classMask == classRI {
		regionals = 1
	}
	end := size
	for end < len(text) {
		character, size = utf8.DecodeRuneInString(text[end:])
		value := unicodeValue(character)
		before, after := previous&classMask, value&classMask
		var join bool
		switch {
		case before == classCR:
			join = after == classLF
		case before == classLF || before == classControl:
			join = false
		case after == classCR || after == classLF || after == classControl:
			join = false
		case before == classL && (after == classL || after == classV || after == classLV || after == classLVT),
			(before == classLV || before == classV) && (after == classV || after == classT),
			(before == classLVT || before == classT) && after == classT,
			after == classExtend || after == classZWJ || after == classSpacingMark,
			before == classPrepend,
			conjunct == 2 && value&bitConsonant != 0,
			pictograph == 2 && value&bitPictographic != 0,
			after == classRI && regionals%2 == 1:
			join = true
		}
		if !join {
			break
		}
		switch {
		case value&bitPictographic != 0:
			pictograph = 1
		case pictograph == 1 && after == classZWJ:
			pictograph = 2
		case pictograph != 1 || after != classExtend:
			pictograph = 0
		}
		switch {
		case value&bitConsonant != 0:
			conjunct = 1
		case conjunct > 0 && value&bitLinker != 0:
			conjunct = 2
		case conjunct > 0 && value&bitIndicExtend != 0:
		default:
			conjunct = 0
		}
		if after != classRI {
			regionals = 0
		} else {
			regionals++
		}
		previous = value
		end += size
	}
	return end
}
