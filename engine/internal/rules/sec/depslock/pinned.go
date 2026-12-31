package depslock

// deno.lock and bun.lock: JSON maps whose keys or items pin name@version.

import (
	"errors"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	registryPin       = regexp.MustCompile(`^((?:@[a-zA-Z0-9._-]+/)?[a-zA-Z0-9._-]+)@([0-9][^_]*)(?:_([^\n\r\x{2028}\x{2029}]+))?$`)
	publicNpmRegistry = regexp.MustCompile(`^https://registry\.npmjs\.org(?:/|$)`)
	// Workspace, linked and local file packages come from the project itself, not from a registry.
	localBunIdentity = regexp.MustCompile(`^(?:@[^/@]+/)?[^@]+@(?:workspace|link|file):`)
	denoLineKey      = regexp.MustCompile(`^[` + jsSpace + `]*"([^"]+)":[` + jsSpace + `]*\{`)
	bunLineKey       = regexp.MustCompile(`^[` + jsSpace + `]*"([^"]+)":[` + jsSpace + `]*\[`)
)

func pinnedNpmPackage(key string, line int, allowPeerSuffix bool) *Package {
	identity := registryPin.FindStringSubmatch(key)
	if identity == nil || !validVersion(identity[2]) || (!allowPeerSuffix && identity[3] != "") {
		return nil
	}
	added := pinned(identity[1], identity[2], line)
	added.ProductionReachability = "unknown"
	return added
}

func (collected *collection) readDeno(request Request) error {
	parsed, err := parseJSON(request.Text)
	if err != nil {
		return err
	}
	lock, isRecord := parsed.(object)
	if !isRecord || member(lock, "version") != "5" {
		shown := "unknown"
		if version, ok := member(lock, "version").(string); ok && isRecord {
			shown = version
		}
		return errors.New("deno.lock version " + shown + " is not supported; use Deno lockfile version 5.")
	}
	npm, hasNpm := field(lock, "npm")
	if _, ok := npm.(object); hasNpm && !ok {
		return errors.New("deno.lock has an invalid npm package map.")
	}
	count := func(value any) []string {
		if _, ok := value.(object); !ok {
			return nil
		}
		keys, _ := entries(value)
		return keys
	}
	collected.result.Skipped.JSR = len(count(member(lock, "jsr")))
	urls := map[string]bool{}
	for _, name := range []string{"remote", "redirects"} {
		for _, url := range count(member(lock, name)) {
			urls[url] = true
		}
	}
	collected.result.Skipped.URL = len(urls)
	lines := lineIndex(request.Text, denoLineKey)
	keys, values := entries(npm)
	for index, key := range keys {
		var added *Package
		if entry, ok := values[index].(object); ok {
			tarball, hasTarball := entry.Get("tarball")
			address, isText := tarball.(string)
			if (!hasTarball && request.DefaultRegistry && !request.Registries.unnamedSource(key) && !request.Registries.privateScope(key)) ||
				(isText && publicNpmRegistry.MatchString(address) && !request.Registries.privateScope(key)) {
				added = pinnedNpmPackage(key, lineOf(lines, key), true)
			}
		}
		if added != nil {
			collected.add(added)
		} else {
			collected.result.Skipped.Other++
		}
	}
	return nil
}

var errBunText = errors.New("bun.lock could not be parsed as text JSON with comments.")

// stringEnd is the index after the string that opens at `start`, and whether it is closed.
func stringEnd(content string, start int) (int, bool) {
	for index := start + 1; index < len(content); index++ {
		switch content[index] {
		case '\\':
			index++
		case '"':
			return index + 1, true
		}
	}
	return len(content), false
}

// bunJSON turns JSON with comments and trailing commas into JSON, in one pass each.
func bunJSON(content string) (string, error) {
	var masked strings.Builder
	for index := 0; index < len(content); {
		switch {
		case content[index] == '"':
			end, _ := stringEnd(content, index)
			masked.WriteString(content[index:end])
			index = end
		case strings.HasPrefix(content[index:], "//"):
			length := strings.IndexAny(content[index:], "\r\n")
			if length < 0 {
				length = len(content) - index
			}
			masked.WriteByte(' ')
			index += length
		case strings.HasPrefix(content[index:], "/*"):
			length := strings.Index(content[index+2:], "*/")
			if length < 0 {
				return "", errBunText
			}
			masked.WriteByte(' ')
			index += length + 4
		default:
			masked.WriteByte(content[index])
			index++
		}
	}
	source := masked.String()
	var strict strings.Builder
	for index := 0; index < len(source); {
		if source[index] == '"' {
			// An unterminated string fails to parse whatever follows it.
			end, closed := stringEnd(source, index)
			if !closed {
				return "", errBunText
			}
			strict.WriteString(source[index:end])
			index = end
			continue
		}
		if source[index] == ',' {
			rest := jskit.TrimStart(source[index+1:])
			if strings.HasPrefix(rest, "}") || strings.HasPrefix(rest, "]") {
				index++
				continue
			}
		}
		strict.WriteByte(source[index])
		index++
	}
	return strict.String(), nil
}

func (collected *collection) readBun(request Request) error {
	strict, err := bunJSON(strings.TrimPrefix(request.Text, "\ufeff"))
	if err != nil {
		return err
	}
	parsed, err := jskit.JSONParse(strict)
	if err != nil {
		return errBunText
	}
	lock, isRecord := parsed.(object)
	version, isNumber := member(lock, "lockfileVersion").(float64)
	if !isRecord || !isNumber || (version != 0 && version != 1 && version != 2 && version != 3) {
		return errors.New("bun.lock uses an unsupported lockfile version; use Bun text lockfile version 0, 1, 2 or 3.")
	}
	packageMap, ok := member(lock, "packages").(object)
	if !ok {
		return errors.New("bun.lock has an invalid packages map.")
	}
	lines := lineIndex(request.Text, bunLineKey)
	keys, values := entries(packageMap)
	for index, key := range keys {
		var identity, registry any
		if items, ok := values[index].([]any); ok {
			if len(items) > 0 {
				identity = items[0]
			}
			if len(items) > 1 {
				registry = items[1]
			}
		}
		name, hasName := identity.(string)
		if hasName && localBunIdentity.MatchString(name) {
			continue
		}
		var added *Package
		address, ok := registry.(string)
		if hasName && ok && !request.Registries.privateScope(name) &&
			((address == "" && request.DefaultRegistry && !request.Registries.unnamedSource(name)) || publicNpmRegistry.MatchString(address)) {
			added = pinnedNpmPackage(name, lineOf(lines, key), false)
		}
		if added != nil {
			collected.add(added)
		} else {
			collected.result.Skipped.Other++
		}
	}
	return nil
}
