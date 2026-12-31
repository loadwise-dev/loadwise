package coreautofocus

import regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"

// Older code asks for the Escape key by its number, `event.keyCode === 27`, or by a constant for that number.

var (
	escapeNumber     = regexp.MustCompile(`\b(?:keyCode|which|charCode)\s*([!=])==?\s*((?:[\w$]+\.)*(?:KEY_ESC(?:APE)?|ESC(?:APE)?(?:_KEY)?)\b|27\b)`)
	anotherKeyNumber = regexp.MustCompile(`\b(?:keyCode|which|charCode)\s*[!=]==?|\bcase\s+[\w$.]+\s*:`)
)

// escapeMentions is where the code names the Escape key, by its name or by its number. `keyCode !== 27` is about the
// other keys unless the handler leaves on them.
func escapeMentions(source string) [][]int {
	found := escapeWords.FindAllStringIndex(source, -1)
	for _, match := range escapeNumber.FindAllStringSubmatchIndex(source, -1) {
		if source[match[2]] == '!' && !leavesOnKey.MatchString(source[match[1]:]) {
			continue
		}
		found = append(found, match[4:6])
	}
	return found
}
