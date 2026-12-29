package jskit

import (
	"strconv"
	"strings"
)

// The host and port steps of the WHATWG URL parser behind `new URL`, which several security rules replay.

// SplitAuthority cuts `host:port` at the first colon outside an IPv6 literal's brackets.
func SplitAuthority(authority string) (host string, port string, hasPort bool) {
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

// ValidURLPort reports whether the URL parser accepts the port: empty, or digits up to 65535.
func ValidURLPort(port string) bool {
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

// ParseIPv4Number reads one part of an IPv4 host: decimal, `0x` hexadecimal or leading-zero octal.
func ParseIPv4Number(part string) (value uint64, ok bool) {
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

// EndsInANumber reports whether the URL parser treats the host as an IPv4 address: its last label is a number.
func EndsInANumber(host string) bool {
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
	if len(last) >= 2 && (strings.HasPrefix(last, "0x") || strings.HasPrefix(last, "0X")) {
		return strings.Trim(last[2:], "0123456789abcdefABCDEF") == ""
	}
	return false
}

// ParsesAsIPv4 reports whether a host that ends in a number is a valid IPv4 address.
func ParsesAsIPv4(host string) bool {
	parts := strings.Split(host, ".")
	if parts[len(parts)-1] == "" && len(parts) > 1 {
		parts = parts[:len(parts)-1]
	}
	if len(parts) > 4 {
		return false
	}
	numbers := make([]uint64, 0, len(parts))
	for _, part := range parts {
		number, ok := ParseIPv4Number(part)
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
