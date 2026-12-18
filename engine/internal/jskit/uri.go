package jskit

import (
	"strings"
	"unicode/utf8"
)

const (
	uriUnreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.!~*'()"
	uriReserved   = ";/?:@&=+$,#"
)

// EncodeURIComponent is encodeURIComponent(text).
func EncodeURIComponent(text string) string {
	return percentEncode(text, uriUnreserved)
}

// EncodeURI is encodeURI(text).
func EncodeURI(text string) string {
	return percentEncode(text, uriUnreserved+uriReserved)
}

func percentEncode(text string, keep string) string {
	const hexDigits = "0123456789ABCDEF"
	var encoded strings.Builder
	for index := 0; index < len(text); index++ {
		character := text[index]
		if character < utf8.RuneSelf && strings.IndexByte(keep, character) >= 0 {
			encoded.WriteByte(character)
			continue
		}
		encoded.WriteByte('%')
		encoded.WriteByte(hexDigits[character>>4])
		encoded.WriteByte(hexDigits[character&0xF])
	}
	return encoded.String()
}

// DecodeURIComponent is decodeURIComponent(text); ok is false where JavaScript throws a URIError.
func DecodeURIComponent(text string) (string, bool) {
	return percentDecode(text, "")
}

// DecodeURI is decodeURI(text); escapes of reserved characters stay escaped. ok is false where JavaScript throws.
func DecodeURI(text string) (string, bool) {
	return percentDecode(text, uriReserved)
}

func percentDecode(text string, preserve string) (string, bool) {
	if !strings.Contains(text, "%") {
		return text, true
	}
	var decoded strings.Builder
	for index := 0; index < len(text); {
		if text[index] != '%' {
			decoded.WriteByte(text[index])
			index++
			continue
		}
		first, valid := hexByteAt(text, index)
		if !valid {
			return "", false
		}
		if first < utf8.RuneSelf {
			if strings.IndexByte(preserve, first) >= 0 {
				decoded.WriteString(text[index : index+3])
			} else {
				decoded.WriteByte(first)
			}
			index += 3
			continue
		}
		sequenceLength := utf8SequenceLength(first)
		if sequenceLength == 0 {
			return "", false
		}
		sequence := []byte{first}
		for offset := 1; offset < sequenceLength; offset++ {
			next, nextValid := hexByteAt(text, index+3*offset)
			if !nextValid {
				return "", false
			}
			sequence = append(sequence, next)
		}
		if !utf8.Valid(sequence) {
			return "", false
		}
		decoded.Write(sequence)
		index += 3 * sequenceLength
	}
	return decoded.String(), true
}

// hexByteAt reads the escape `%XX` at the index.
func hexByteAt(text string, index int) (byte, bool) {
	if index+2 >= len(text) || text[index] != '%' {
		return 0, false
	}
	high, low := hexValue(text[index+1]), hexValue(text[index+2])
	if high > 15 || low > 15 {
		return 0, false
	}
	return byte(high<<4 | low), true
}

func hexValue(character byte) int {
	if value := digitValue(character); value < 16 {
		return value
	}
	return 16
}

// utf8SequenceLength is the length announced by a leading byte, or 0 for a continuation or invalid lead byte.
func utf8SequenceLength(lead byte) int {
	switch {
	case lead&0xE0 == 0xC0:
		return 2
	case lead&0xF0 == 0xE0:
		return 3
	case lead&0xF8 == 0xF0:
		return 4
	}
	return 0
}
