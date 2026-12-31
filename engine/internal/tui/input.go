package tui

// The keypress decoder of node:readline (emitKeys), so a terminal's bytes name the same keys.

import (
	"strings"
	"time"
	"unicode/utf8"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const escape = '\x1b'

// escapeTimeout is readline's wait for the rest of a sequence after input that ends with Escape.
const escapeTimeout = 500 * time.Millisecond

// noRune is the empty string readline sends the decoder when that wait ends.
const noRune rune = -1

type keypress struct {
	text    string
	pressed key
}

var (
	numberCode = regexp.MustCompile(`^(?:([0-9][0-9]?)(?:;([0-9]))?([~^$])|([0-9]{3}~))$`)
	letterCode = regexp.MustCompile(`^(?:([0-9];)?([0-9]))?([A-Za-z])$`)
)

var escapeNames = map[string]key{}

func init() {
	add := func(name string, pressed key, codes ...string) {
		for _, code := range codes {
			pressed.name = name
			escapeNames[code] = pressed
		}
	}
	plain, shift, ctrl := key{}, key{shift: true}, key{ctrl: true}
	add("f1", plain, "[P", "OP", "[11~", "[[A")
	add("f2", plain, "[Q", "OQ", "[12~", "[[B")
	add("f3", plain, "[R", "OR", "[13~", "[[C")
	add("f4", plain, "[S", "OS", "[14~", "[[D")
	add("f5", plain, "[[E", "[15~")
	add("f6", plain, "[17~")
	add("f7", plain, "[18~")
	add("f8", plain, "[19~")
	add("f9", plain, "[20~")
	add("f10", plain, "[21~")
	add("f11", plain, "[23~")
	add("f12", plain, "[24~")
	add("paste-start", plain, "[200~")
	add("paste-end", plain, "[201~")
	add("up", plain, "[A", "OA")
	add("down", plain, "[B", "OB")
	add("right", plain, "[C", "OC")
	add("left", plain, "[D", "OD")
	add("clear", plain, "[E", "OE")
	add("end", plain, "[F", "OF", "[4~", "[8~")
	add("home", plain, "[H", "OH", "[1~", "[7~")
	add("insert", plain, "[2~")
	add("delete", plain, "[3~")
	add("pageup", plain, "[5~", "[[5~")
	add("pagedown", plain, "[6~", "[[6~")
	for name, letter := range map[string]string{"up": "a", "down": "b", "right": "c", "left": "d", "clear": "e"} {
		add(name, shift, "["+letter)
		add(name, ctrl, "O"+letter)
	}
	for name, number := range map[string]string{"insert": "2", "delete": "3", "pageup": "5", "pagedown": "6",
		"home": "7", "end": "8"} {
		add(name, shift, "["+number+"$")
		add(name, ctrl, "["+number+"^")
	}
	add("tab", shift, "[Z")
}

// commandCode reads the key code and modifier of a command; the modifier stays as it was when the command has none.
func commandCode(command string, modifier int) (string, int) {
	if match := numberCode.FindStringSubmatch(command); match != nil {
		if match[4] != "" {
			return match[4], modifier
		}
		return match[1] + match[3], encodedModifier(match[2], modifier)
	}
	if match := letterCode.FindStringSubmatch(command); match != nil {
		return match[3], encodedModifier(match[2], modifier)
	}
	return command, modifier
}

func encodedModifier(digits string, fallback int) int {
	if digits == "" {
		return fallback
	}
	return int(digits[0]-'0') - 1
}

// decodeKey reads one key from the start of runes. done is false while the sequence needs more of them; emit is false
// for a sequence that names nothing.
func decodeKey(runes []rune) (event keypress, emit, done bool) {
	used := 0
	exhausted := false
	next := func() rune {
		if used >= len(runes) {
			exhausted = true
			return 0
		}
		used++
		return runes[used-1]
	}
	var sequence strings.Builder
	take := func() rune {
		character := next()
		if !exhausted && character != noRune {
			sequence.WriteRune(character)
		}
		return character
	}
	character := take()
	var pressed key
	named, escaped := false, false
	if character == escape {
		escaped = true
		if character = take(); character == escape {
			character = take()
		}
	}
	if exhausted {
		return keypress{}, false, false
	}
	switch {
	case escaped && (character == 'O' || character == '['):
		code := string(character)
		modifier := 0
		if character == 'O' {
			character = take()
			if character >= '0' && character <= '9' {
				modifier = int(character-'0') - 1
				character = take()
			}
			if character != noRune {
				code += string(character)
			}
		} else {
			if character = take(); character == '[' {
				code += "["
				character = take()
			}
			start := sequence.Len() - 1
			if character == noRune {
				start = sequence.Len()
			}
			digit := func() bool { return !exhausted && character >= '0' && character <= '9' }
			for range 3 {
				if !digit() {
					break
				}
				character = take()
			}
			if !exhausted && character == ';' {
				if character = take(); digit() {
					take()
				}
			}
			command := ""
			if !exhausted {
				command = sequence.String()[max(0, start):]
			}
			var suffix string
			suffix, modifier = commandCode(command, modifier)
			code += suffix
		}
		if exhausted {
			return keypress{}, false, false
		}
		pressed = escapeNames[code]
		if pressed.name == "" {
			pressed.name = "undefined"
		}
		pressed.ctrl = pressed.ctrl || modifier&4 != 0
		pressed.meta = modifier&10 != 0
		pressed.shift = pressed.shift || modifier&1 != 0
		named = true
	case character == '\r':
		pressed, named = key{name: "return", meta: escaped}, true
	case character == '\n':
		pressed, named = key{name: "enter", meta: escaped}, true
	case character == '\t':
		pressed, named = key{name: "tab", meta: escaped}, true
	case character == '\b' || character == 0x7F:
		pressed, named = key{name: "backspace", meta: escaped}, true
	case character == escape:
		pressed, named = key{name: "escape", meta: escaped}, true
	case character == ' ':
		pressed, named = key{name: "space", meta: escaped}, true
	case !escaped && character >= 0 && character <= 0x1A:
		pressed, named = key{name: string(character + 'a' - 1), ctrl: true}, true
	case character >= '0' && character <= '9' || character >= 'a' && character <= 'z' ||
		character >= 'A' && character <= 'Z':
		upper := character >= 'A' && character <= 'Z'
		name := character
		if upper {
			name += 'a' - 'A'
		}
		pressed, named = key{name: string(name), shift: upper, meta: escaped}, true
	case escaped:
		if character == noRune {
			pressed.name, named = "escape", true
		}
		pressed.meta = true
	}
	event = keypress{pressed: pressed}
	if !escaped {
		event.text = sequence.String()
	}
	emit = named || escaped || utf8.RuneCountInString(sequence.String()) == 1
	return event, emit, true
}

// keyDecoder turns a terminal's input into keypresses.
type keyDecoder struct {
	pending []rune
	partial []byte
}

func (decoder *keyDecoder) push(character rune, emit func(keypress)) {
	decoder.pending = append(decoder.pending, character)
	event, emits, done := decodeKey(decoder.pending)
	if !done {
		return
	}
	decoder.pending = decoder.pending[:0]
	if emits {
		emit(event)
	}
}

// feed decodes one read. It reports whether readline would now wait for the rest of an Escape sequence.
func (decoder *keyDecoder) feed(input []byte, emit func(keypress)) (waitsAfterEscape bool) {
	input = append(decoder.partial, input...)
	last := noRune
	for len(input) > 0 {
		if !utf8.FullRune(input) {
			break
		}
		character, size := utf8.DecodeRune(input)
		input = input[size:]
		last = character
		decoder.push(character, emit)
	}
	decoder.partial = append([]byte(nil), input...)
	return last == escape
}

func (decoder *keyDecoder) expire(emit func(keypress)) {
	if len(decoder.pending) > 0 {
		decoder.push(noRune, emit)
	}
}
