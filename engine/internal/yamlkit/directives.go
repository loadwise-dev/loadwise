// Port of node_modules/yaml/dist/doc/directives.js (npm yaml 2.9.1).
package yamlkit

import (
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// YamlDirective is the `yaml` property of Directives: the version the %YAML directive named.
type YamlDirective struct {
	Explicit bool
	Version  string
}

type tagPrefix struct {
	handle string
	prefix string
}

// Directives holds the %YAML and %TAG directives of a document.
type Directives struct {
	// DocStart is the directives-end marker `---`.
	DocStart bool
	// DocEnd is the doc-end marker `...`.
	DocEnd bool
	Yaml   YamlDirective
	// tags keeps the handles in the order a JS object lists them.
	tags           []tagPrefix
	atNextDocument bool
}

const defaultTagHandle = "!!"
const defaultTagPrefix = "tag:yaml.org,2002:"

func defaultTags() []tagPrefix {
	return []tagPrefix{{handle: defaultTagHandle, prefix: defaultTagPrefix}}
}

// NewDirectives is `new Directives({ version })`.
func NewDirectives(version string) *Directives {
	return &Directives{Yaml: YamlDirective{Version: version}, tags: defaultTags()}
}

func (directives *Directives) copyOf() *Directives {
	return &Directives{Yaml: directives.Yaml, tags: append([]tagPrefix(nil), directives.tags...)}
}

func (directives *Directives) setTag(handle, prefix string) {
	for index := range directives.tags {
		if directives.tags[index].handle == handle {
			directives.tags[index].prefix = prefix
			return
		}
	}
	directives.tags = append(directives.tags, tagPrefix{handle: handle, prefix: prefix})
}

func (directives *Directives) tagPrefixOf(handle string) string {
	for _, entry := range directives.tags {
		if entry.handle == handle {
			return entry.prefix
		}
	}
	return ""
}

// atDocument returns the directives for the current document and updates the stream state according to the
// current version's spec.
func (directives *Directives) atDocument() *Directives {
	result := directives.copyOf()
	switch directives.Yaml.Version {
	case "1.1":
		directives.atNextDocument = true
	case "1.2":
		directives.atNextDocument = false
		directives.Yaml = YamlDirective{Explicit: false, Version: "1.2"}
		directives.tags = defaultTags()
	}
	return result
}

// add handles a directive line; onError(offset, message, warning) may be called even if the action was successful.
func (directives *Directives) add(line string, onError func(offset int, message string, warning bool)) bool {
	if directives.atNextDocument {
		directives.Yaml = YamlDirective{Explicit: false, Version: "1.1"}
		directives.tags = defaultTags()
		directives.atNextDocument = false
	}
	parts := strings.FieldsFunc(jskit.Trim(line), func(character rune) bool { return character == ' ' || character == '\t' })
	name := ""
	if len(parts) > 0 {
		name = parts[0]
		parts = parts[1:]
	}
	switch name {
	case "%TAG":
		if len(parts) != 2 {
			onError(0, "%TAG directive should contain exactly two parts", false)
			if len(parts) < 2 {
				return false
			}
		}
		directives.setTag(parts[0], parts[1])
		return true
	case "%YAML":
		directives.Yaml.Explicit = true
		if len(parts) != 1 {
			onError(0, "%YAML directive should contain exactly one part", false)
			return false
		}
		version := parts[0]
		if version == "1.1" || version == "1.2" {
			directives.Yaml.Version = version
			return true
		}
		onError(6, "Unsupported YAML version "+version, isVersionNumber(version))
		return false
	default:
		onError(0, "Unknown directive "+name, true)
		return false
	}
}

// isVersionNumber is `/^\d+\.\d+$/.test(text)`.
func isVersionNumber(text string) bool {
	dot := strings.IndexByte(text, '.')
	if dot <= 0 || dot == len(text)-1 {
		return false
	}
	for index := 0; index < len(text); index++ {
		if index != dot && (text[index] < '0' || text[index] > '9') {
			return false
		}
	}
	return true
}

// tagName resolves a tag, matching handles to those defined in %TAG directives. It returns the resolved tag,
// which may also be the non-specific tag "!" or a "!local" tag; ok is false for an unresolvable tag (the JS null).
func (directives *Directives) tagName(source string, onError func(message string)) (string, bool) {
	if source == "!" {
		return "!", true // non-specific tag
	}
	if source[0] != '!' {
		onError("Not a valid tag: " + source)
		return "", false
	}
	if len(source) > 1 && source[1] == '<' {
		verbatim := jskit.Slice(source, 2, -1)
		if verbatim == "!" || verbatim == "!!" {
			onError("Verbatim tags aren't resolved, so " + source + " is invalid.")
			return "", false
		}
		if source[len(source)-1] != '>' {
			onError("Verbatim tags must end with a >")
		}
		return verbatim, true
	}
	lastBang := strings.LastIndexByte(source, '!')
	handle, suffix := source[:lastBang+1], source[lastBang+1:]
	if suffix == "" {
		onError("The " + source + " tag has no suffix")
	}
	if prefix := directives.tagPrefixOf(handle); prefix != "" {
		decoded, err := decodeURIComponent(suffix)
		if err != nil {
			onError("URIError: URI malformed")
			return "", false
		}
		return prefix + decoded, true
	}
	if handle == "!" {
		return source, true // local tag
	}
	onError("Could not resolve tag: " + source)
	return "", false
}

// tagString is the printable form of a fully resolved tag, taking into account current tag prefixes and defaults.
func (directives *Directives) tagString(tag string) string {
	for _, entry := range directives.tags {
		if strings.HasPrefix(tag, entry.prefix) {
			return entry.handle + escapeTagName(tag[len(entry.prefix):])
		}
	}
	if tag != "" && tag[0] == '!' {
		return tag
	}
	return "!<" + tag + ">"
}

var tagNameEscapes = strings.NewReplacer("!", "%21", ",", "%2C", "[", "%5B", "]", "%5D", "{", "%7B", "}", "%7D")

func escapeTagName(name string) string { return tagNameEscapes.Replace(name) }

var errMalformedURI = errors.New("URI malformed")

// decodeURIComponent is the JavaScript function: percent escapes must form valid UTF-8.
func decodeURIComponent(text string) (string, error) {
	if !strings.Contains(text, "%") {
		return text, nil
	}
	var decoded strings.Builder
	for index := 0; index < len(text); index++ {
		if text[index] != '%' {
			decoded.WriteByte(text[index])
			continue
		}
		if index+2 >= len(text) {
			return "", errMalformedURI
		}
		high, low := hexValue(text[index+1]), hexValue(text[index+2])
		if high < 0 || low < 0 {
			return "", errMalformedURI
		}
		decoded.WriteByte(byte(high<<4 | low))
		index += 2
	}
	if !utf8.ValidString(decoded.String()) {
		return "", errMalformedURI
	}
	return decoded.String(), nil
}

func hexValue(character byte) int {
	switch {
	case character >= '0' && character <= '9':
		return int(character - '0')
	case character >= 'a' && character <= 'f':
		return int(character-'a') + 10
	case character >= 'A' && character <= 'F':
		return int(character-'A') + 10
	}
	return -1
}
