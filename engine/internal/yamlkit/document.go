// Port of node_modules/yaml/dist/{public-api,doc/Document,compose/composer}.js (npm yaml 2.9.1): the parse side.
package yamlkit

import (
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Options are the parse options of npm yaml that the engine supports. Start from NewOptions: the zero value is not
// the default configuration.
type Options struct {
	// Version is the YAML version, "1.2" (the default; "" stands for it), "1.1" or "next".
	Version string
	// Strict makes the composer report more problems; default true.
	Strict bool
	// UniqueKeys reports duplicate map keys as errors; default true.
	UniqueKeys bool
	// StringKeys requires every map key to be a string; default false.
	StringKeys bool
	// Merge adds the `<<` merge key tag to the schema; default false.
	Merge bool
	// PrettyErrors adds line and column and a source excerpt to every error; default true.
	PrettyErrors bool
	// LogLevel is "silent", "error", "warn" (the default) or "debug". Only "silent" changes what is parsed.
	LogLevel string
	// LineCounter receives the line starts while parsing; PrettyErrors without one creates its own.
	LineCounter *LineCounter
}

// NewOptions returns the default options of npm yaml.
func NewOptions() *Options {
	return &Options{Version: "1.2", Strict: true, UniqueKeys: true, PrettyErrors: true, LogLevel: "warn"}
}

// Document is a parsed YAML document.
type Document struct {
	// Contents is the root node; nil for the JS null.
	Contents Node
	// CommentBefore is a comment before this document, Comment one immediately after it.
	CommentBefore string
	Comment       string
	Errors        []*YAMLError
	Warnings      []*YAMLError
	Options       *Options
	Directives    *Directives
	Schema        *Schema
	// Range is `[start, valueEnd, end]` in UTF-16 code units.
	Range    [3]int
	HasRange bool
	// aliasTargets is built by the first alias lookup; a document is not edited after that.
	aliasTargets map[*Alias]Node
}

// Stream is the result of ParseAllDocuments. For an empty stream Documents is empty and Empty is true, and the
// remaining fields describe the stream.
type Stream struct {
	Documents  []*Document
	Empty      bool
	Comment    string
	Directives *Directives
	Errors     []*YAMLError
	Warnings   []*YAMLError
}

func (options *Options) withDefaultVersion() string {
	if options.Version == "" {
		return "1.2"
	}
	return options.Version
}

// newComposedDocument is `new Document(undefined, { _directives, ...options })`.
func newComposedDocument(options *Options, directives *Directives) *Document {
	copied := *options
	doc := &Document{Options: &copied}
	version := options.withDefaultVersion()
	if directives != nil {
		doc.Directives = directives.atDocument()
		if doc.Directives.Yaml.Explicit {
			version = doc.Directives.Yaml.Version
		}
	} else {
		doc.Directives = NewDirectives(version)
	}
	doc.setSchema(version)
	return doc
}

// NewDocument is `new Document(undefined, options)`: an empty document.
func NewDocument(options *Options) *Document {
	if options == nil {
		options = NewOptions()
	}
	return newComposedDocument(options, nil)
}

func (doc *Document) setSchema(version string) {
	doc.Directives.Yaml.Version = version
	if version == "1.1" {
		doc.Schema = newYaml11Schema()
		return
	}
	doc.Schema = newSchema(doc.Options.Merge)
}

// Get is `doc.get(key, keepScalar)`.
func (doc *Document) Get(key any, keepScalar bool) any {
	if collection, ok := doc.Contents.(Collection); ok {
		return collection.Get(key, keepScalar)
	}
	return nil
}

// GetIn is `doc.getIn(path, keepScalar)`.
func (doc *Document) GetIn(path []any, keepScalar bool) any {
	if len(path) == 0 {
		if scalar := AsScalar(doc.Contents); scalar != nil && !keepScalar {
			return scalar.Value
		}
		if doc.Contents == nil {
			return nil
		}
		return doc.Contents
	}
	if collection, ok := doc.Contents.(Collection); ok {
		return GetIn(collection, path, keepScalar)
	}
	return nil
}

// Has is `doc.has(key)`.
func (doc *Document) Has(key any) bool {
	if collection, ok := doc.Contents.(Collection); ok {
		return collection.Has(key)
	}
	return false
}

// HasIn is `doc.hasIn(path)`.
func (doc *Document) HasIn(path []any) bool {
	if len(path) == 0 {
		return true
	}
	if collection, ok := doc.Contents.(Collection); ok {
		return HasIn(collection, path)
	}
	return false
}

// parseOptions is `parseOptions(options)` of public-api.js.
func parseOptions(options *Options) (*LineCounter, bool) {
	prettyErrors := options.PrettyErrors
	lineCounter := options.LineCounter
	if lineCounter == nil && prettyErrors {
		lineCounter = &LineCounter{}
	}
	return lineCounter, prettyErrors
}

// prettifyAll adds positions and excerpts to the errors and warnings of docs. The source is encoded once, and only when
// there is something to report.
func prettifyAll(source string, lineCounter *LineCounter, docs []*Document) {
	var units []uint16
	for _, doc := range docs {
		for _, list := range [][]*YAMLError{doc.Errors, doc.Warnings} {
			for _, yamlError := range list {
				if units == nil {
					units = utf16.Encode([]rune(source))
				}
				prettifyError(units, lineCounter, yamlError)
			}
		}
	}
}

func newLineCounterHook(lineCounter *LineCounter) func(int) {
	if lineCounter == nil {
		return nil
	}
	return lineCounter.AddNewLine
}

// ParseAllDocuments parses the input as a stream of YAML documents, separated from each other by `...` or `---`
// marker lines.
func ParseAllDocuments(source string, options *Options) *Stream {
	if options == nil {
		options = NewOptions()
	}
	lineCounter, prettyErrors := parseOptions(options)
	tokens := ParseAll(source, newLineCounterHook(lineCounter))
	composer := newComposer(options)
	docs := composer.compose(tokens, false, -1)
	if prettyErrors && lineCounter != nil {
		prettifyAll(source, lineCounter, docs)
	}
	if len(docs) > 0 {
		return &Stream{Documents: docs}
	}
	return &Stream{
		Empty: true, Comment: parsePrelude(composer.prelude).comment, Directives: composer.directives,
		Errors: composer.errors, Warnings: composer.warnings,
	}
}

// ParseDocument parses an input string into a single Document.
func ParseDocument(source string, options *Options) *Document {
	if options == nil {
		options = NewOptions()
	}
	lineCounter, prettyErrors := parseOptions(options)
	tokens := ParseAll(source, newLineCounterHook(lineCounter))
	composer := newComposer(options)
	docs := composer.compose(tokens, true, jskit.Length(source))
	// `doc` is always set by compose.end(true) at the very latest
	doc := docs[0]
	if len(docs) > 1 && doc.Options.LogLevel != "silent" {
		second := docs[1]
		doc.Errors = append(doc.Errors, newParseError([2]int{second.Range[0], second.Range[1]}, CodeMultipleDocs,
			"Source contains multiple documents; please use YAML.parseAllDocuments()"))
	}
	if prettyErrors && lineCounter != nil {
		prettifyAll(source, lineCounter, docs[:1])
	}
	return doc
}

// Parse is `YAML.parse(source, options)`: the document as plain values (see ToJS), or the first error. Warnings are
// not logged.
func Parse(source string, options *Options, toJSOptions *ToJSOptions) (any, error) {
	if options == nil {
		options = NewOptions()
	}
	doc := ParseDocument(source, options)
	if len(doc.Errors) > 0 {
		if doc.Options.LogLevel != "silent" {
			return nil, doc.Errors[0]
		}
		doc.Errors = nil
	}
	return doc.ToJS(toJSOptions)
}
