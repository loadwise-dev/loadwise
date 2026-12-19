package injectionmysql

import (
	"net/netip"
	neturl "net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Go-only: `URL.canParse(text)` and `new URL(text).host` of the WHATWG URL parser (no base URL), for the text
// startsWithFixedConstant of open-redirect.ts hands them. The parser follows the spec's basic URL parser for the scheme,
// authority, host, port, IPv6 and IPv4 rules. Deviations: a non-ASCII host of a special scheme is accepted without
// running IDNA (a punycode label is only checked for being non-empty), and the IPv6 text is validated by net/netip.

var specialSchemes = map[string]bool{"ftp": true, "file": true, "http": true, "https": true, "ws": true, "wss": true}

// parseUrlHost parses text; ok is false where URL.canParse is false, and host is `url.host` (the host of the
// authority, "" where the URL has none).
func parseUrlHost(text string) (host string, ok bool) {
	input := strings.TrimFunc(text, func(character rune) bool { return character <= 0x20 })
	input = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(input)
	scheme, rest, found := splitScheme(input)
	if !found {
		return "", false
	}
	if scheme == "file" {
		return parseFileHost(rest)
	}
	special := specialSchemes[scheme]
	var authority string
	if special {
		trimmed := strings.TrimLeft(rest, "/\\")
		authority = trimmed
		if end := strings.IndexAny(trimmed, "/\\?#"); end >= 0 {
			authority = trimmed[:end]
		}
	} else {
		if !strings.HasPrefix(rest, "//") {
			return "", true
		}
		authority = rest[2:]
		if end := strings.IndexAny(authority, "/?#"); end >= 0 {
			authority = authority[:end]
		}
	}
	return parseAuthority(authority, special)
}

// splitScheme reads `^[a-z][a-z\d+.-]*:` and lowercases the scheme.
func splitScheme(input string) (scheme string, rest string, found bool) {
	if input == "" || !isAsciiLetter(input[0]) {
		return "", "", false
	}
	for index := 1; index < len(input); index++ {
		character := input[index]
		if character == ':' {
			return strings.ToLower(input[:index]), input[index+1:], true
		}
		if !isAsciiLetter(character) && !(character >= '0' && character <= '9') && character != '+' && character != '.' && character != '-' {
			return "", "", false
		}
	}
	return "", "", false
}

func isAsciiLetter(character byte) bool {
	return (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z')
}

func isUrlSlash(character byte) bool {
	return character == '/' || character == '\\'
}

// parseFileHost is the file scheme's host: `file:/x` has none, `file://host/x` has one, and a Windows drive letter in
// the host position is the start of the path.
func parseFileHost(rest string) (host string, ok bool) {
	if len(rest) < 2 || !isUrlSlash(rest[0]) || !isUrlSlash(rest[1]) {
		return "", true
	}
	buffer := rest[2:]
	if end := strings.IndexAny(buffer, "/\\?#"); end >= 0 {
		buffer = buffer[:end]
	}
	isDriveLetter := len(buffer) == 2 && isAsciiLetter(buffer[0]) && (buffer[1] == ':' || buffer[1] == '|')
	if isDriveLetter || buffer == "" {
		return "", true
	}
	parsed, parsedOk := parseDomainHost(buffer)
	if !parsedOk {
		return "", false
	}
	if parsed == "localhost" {
		return "", true
	}
	return parsed, true
}

func parseAuthority(authority string, special bool) (host string, ok bool) {
	if at := strings.LastIndex(authority, "@"); at >= 0 {
		authority = authority[at+1:]
		if authority == "" {
			return "", false
		}
	}
	hostText, port, hasPort := splitAuthority(authority)
	if hasPort && hostText == "" {
		return "", false
	}
	if hasPort && !validUrlPort(port) {
		return "", false
	}
	if special {
		if hostText == "" {
			return "", false
		}
		return parseSpecialHost(hostText)
	}
	return parseOpaqueHost(hostText)
}

// splitAuthority ends the host at the first colon outside square brackets.
func splitAuthority(authority string) (host string, port string, hasPort bool) {
	insideBrackets := false
	for index := 0; index < len(authority); index++ {
		switch authority[index] {
		case '[':
			insideBrackets = true
		case ']':
			insideBrackets = false
		case ':':
			if !insideBrackets {
				return authority[:index], authority[index+1:], true
			}
		}
	}
	return authority, "", false
}

func validUrlPort(port string) bool {
	for index := 0; index < len(port); index++ {
		if port[index] < '0' || port[index] > '9' {
			return false
		}
	}
	digits := strings.TrimLeft(port, "0")
	if len(digits) > 5 {
		return false
	}
	if digits == "" {
		return true
	}
	number, err := strconv.Atoi(digits)
	return err == nil && number <= 65535
}

func parseIpv6Host(host string) (parsed string, ok bool) {
	if !strings.HasSuffix(host, "]") || strings.Contains(host, "%") {
		return "", false
	}
	address, err := netip.ParseAddr(host[1 : len(host)-1])
	if err != nil || !address.Is6() {
		return "", false
	}
	return host, true
}

func parseSpecialHost(host string) (parsed string, ok bool) {
	if strings.HasPrefix(host, "[") {
		return parseIpv6Host(host)
	}
	return parseDomainHost(host)
}

func parseDomainHost(host string) (parsed string, ok bool) {
	decoded, err := neturl.PathUnescape(host)
	if err != nil {
		decoded = host
	}
	if !utf8.ValidString(decoded) {
		return "", false
	}
	domain := strings.ToLower(decoded)
	if domain == "" || strings.ContainsFunc(domain, isForbiddenDomainCodePoint) {
		return "", false
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "xn--" {
			return "", false
		}
	}
	if !endsInANumber(domain) {
		return domain, true
	}
	if !parsesAsIpv4(domain) {
		return "", false
	}
	return domain, true
}

// parseOpaqueHost is the host of a non-special URL: any text without a forbidden host code point (`%` is allowed).
func parseOpaqueHost(host string) (parsed string, ok bool) {
	if strings.HasPrefix(host, "[") {
		return parseIpv6Host(host)
	}
	if strings.ContainsFunc(host, isForbiddenHostCodePoint) {
		return "", false
	}
	return host, true
}

func isForbiddenHostCodePoint(character rune) bool {
	return character == 0 || character == ' ' || strings.ContainsRune("#/:<>?@[\\]^|", character)
}

func isForbiddenDomainCodePoint(character rune) bool {
	return character <= 0x20 || character == 0x7f || strings.ContainsRune("#%/:<>?@[\\]^|", character)
}

// parseIpv4Number is the WHATWG IPv4 number parser; ok is false on a failure or a value beyond 64 bits.
func parseIpv4Number(part string) (value uint64, ok bool) {
	if part == "" {
		return 0, false
	}
	radix := 10
	if len(part) >= 2 && (strings.HasPrefix(part, "0x") || strings.HasPrefix(part, "0X")) {
		part = part[2:]
		radix = 16
	} else if len(part) >= 2 && part[0] == '0' {
		part = part[1:]
		radix = 8
	}
	if part == "" {
		return 0, true
	}
	parsed, err := strconv.ParseUint(part, radix, 64)
	return parsed, err == nil
}

func endsInANumber(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" {
		if len(parts) == 1 {
			return false
		}
		parts = parts[:len(parts)-1]
	}
	last := parts[len(parts)-1]
	if last != "" && strings.Trim(last, "0123456789") == "" {
		return true
	}
	_, ok := parseIpv4Number(last)
	return ok && (strings.HasPrefix(last, "0x") || strings.HasPrefix(last, "0X"))
}

func parsesAsIpv4(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return false
	}
	numbers := make([]uint64, 0, len(parts))
	for _, part := range parts {
		number, ok := parseIpv4Number(part)
		if !ok {
			return false
		}
		numbers = append(numbers, number)
	}
	for _, number := range numbers[:len(numbers)-1] {
		if number > 255 {
			return false
		}
	}
	limit := uint64(1) << (8 * uint(5-len(numbers)))
	return numbers[len(numbers)-1] < limit
}
