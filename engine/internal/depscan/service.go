package depscan

// The configured OSV service: LOADWISE_OSV_URL, read as the WHATWG URL standard reads it, and the lifetime of cached
// answers.

import (
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/idna"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const (
	osvOrigin          = "https://api.osv.dev"
	maxCacheAgeSeconds = 24 * 60 * 60
)

var loopbackHosts = []string{"127.0.0.1", "[::1]", "localhost"}

var errInvalidOrigin = errors.New("LOADWISE_OSV_URL needs an HTTPS origin or a loopback HTTP origin.")

var schemeSlashes = regexp.MustCompile(`^(?i)(https?):[/\\]*`)

// configuredService is the origin the lookup asks: HTTPS anywhere, HTTP only on this machine, and nothing but an
// origin.
func configuredService(getenv func(string) string) (origin string, loopback bool, err error) {
	configured := getenv("LOADWISE_OSV_URL")
	if configured == "" {
		return osvOrigin, false, nil
	}
	trimmed := strings.TrimFunc(configured, func(character rune) bool { return character <= ' ' })
	trimmed = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(trimmed)
	match := schemeSlashes.FindStringSubmatch(trimmed)
	if match == nil {
		return "", false, errInvalidOrigin
	}
	scheme := strings.ToLower(match[1])
	rest := trimmed[len(match[0]):]
	authority, tail := rest, ""
	if end := strings.IndexAny(rest, `/\?#`); end >= 0 {
		authority, tail = rest[:end], rest[end:]
	}
	if at := strings.LastIndexByte(authority, '@'); at >= 0 {
		if strings.Trim(authority[:at], ":") != "" {
			return "", false, errInvalidOrigin
		}
		authority = authority[at+1:]
	}
	host, port, ok := splitAuthority(authority)
	if !ok || !isRootPath(tail) {
		return "", false, errInvalidOrigin
	}
	loopback = slices.Contains(loopbackHosts, host)
	if scheme == "http" && !loopback {
		return "", false, errInvalidOrigin
	}
	origin = scheme + "://" + host
	if port >= 0 && !(scheme == "https" && port == 443) && !(scheme == "http" && port == 80) {
		origin += ":" + strconv.Itoa(port)
	}
	return origin, loopback, nil
}

// isRootPath says the text after the authority is the path "/" with an empty query and fragment.
func isRootPath(tail string) bool {
	path, fragment, _ := strings.Cut(tail, "#")
	path, query, _ := strings.Cut(path, "?")
	if query != "" || fragment != "" {
		return false
	}
	segments := strings.Split(strings.ReplaceAll(path, `\`, "/"), "/")
	for index, segment := range segments {
		switch strings.ReplaceAll(strings.ToLower(segment), "%2e", ".") {
		case ".", "..":
		case "":
			// Every empty segment but the leading and trailing ones stays in the path.
			if index > 1 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func splitAuthority(authority string) (host string, port int, ok bool) {
	port = -1
	portText := ""
	if strings.HasPrefix(authority, "[") {
		end := strings.IndexByte(authority, ']')
		if end < 0 {
			return "", 0, false
		}
		address, err := netip.ParseAddr(authority[1:end])
		if err != nil || !address.Is6() || address.Zone() != "" {
			return "", 0, false
		}
		text := address.String()
		if address.Is4In6() {
			mapped := address.As4()
			text = "::ffff:" + strconv.FormatUint(uint64(mapped[0])<<8|uint64(mapped[1]), 16) + ":" +
				strconv.FormatUint(uint64(mapped[2])<<8|uint64(mapped[3]), 16)
		}
		host = "[" + text + "]"
		after := authority[end+1:]
		if after != "" && !strings.HasPrefix(after, ":") {
			return "", 0, false
		}
		portText = strings.TrimPrefix(after, ":")
	} else {
		var name string
		name, portText, _ = strings.Cut(authority, ":")
		decoded, err := url.PathUnescape(name)
		if err != nil {
			decoded = name
		}
		ascii, err := idna.Lookup.ToASCII(decoded)
		if err != nil {
			// The lookup profile refuses labels the URL standard keeps, such as those with an underscore.
			if strings.ContainsFunc(decoded, func(character rune) bool { return character > 127 }) {
				return "", 0, false
			}
			ascii = strings.ToLower(decoded)
		}
		if ascii == "" || strings.ContainsAny(ascii, " #%/:<>?@[\\]^|\x00\x7f") {
			return "", 0, false
		}
		host, ok = canonicalHost(ascii)
		if !ok {
			return "", 0, false
		}
	}
	if portText != "" {
		number, err := strconv.ParseUint(portText, 10, 16)
		if err != nil {
			return "", 0, false
		}
		port = int(number)
	}
	return host, port, true
}

var numericLabel = regexp.MustCompile(`^(?:\d+|0[xX][0-9a-fA-F]*)$`)

// canonicalHost writes a host that ends in a number as the IPv4 address it stands for, such as 127.1.
func canonicalHost(host string) (string, bool) {
	labels := strings.Split(strings.TrimSuffix(host, "."), ".")
	if !numericLabel.MatchString(labels[len(labels)-1]) {
		return host, true
	}
	if len(labels) > 4 {
		return "", false
	}
	var address uint64
	for index, label := range labels {
		base, digits := 10, label
		switch {
		case strings.HasPrefix(label, "0x") || strings.HasPrefix(label, "0X"):
			base, digits = 16, label[2:]
		case len(label) > 1 && label[0] == '0':
			base, digits = 8, label[1:]
		}
		var number uint64
		if digits != "" {
			parsed, err := strconv.ParseUint(digits, base, 64)
			if err != nil {
				return "", false
			}
			number = parsed
		}
		if index < len(labels)-1 {
			if number > 255 {
				return "", false
			}
			address |= number << (24 - 8*index)
			continue
		}
		if number >= uint64(1)<<(8*(5-len(labels))) {
			return "", false
		}
		address |= number
	}
	return netip.AddrFrom4([4]byte{byte(address >> 24), byte(address >> 16), byte(address >> 8), byte(address)}).String(), true
}

var wholeSeconds = regexp.MustCompile(`^\d+$`)

// cacheLifetime is how long a cached answer stands, in milliseconds.
func cacheLifetime(lookupEnv func(string) (string, bool)) (float64, error) {
	configured, set := lookupEnv("LOADWISE_OSV_CACHE_TTL_SECONDS")
	if !set {
		return maxCacheAgeSeconds * 1000, nil
	}
	seconds, err := strconv.ParseFloat(configured, 64)
	if !wholeSeconds.MatchString(configured) || err != nil || seconds > maxCacheAgeSeconds {
		return 0, errors.New("LOADWISE_OSV_CACHE_TTL_SECONDS needs a whole number from 0 to 86400.")
	}
	return seconds * 1000, nil
}
