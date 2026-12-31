// Package depslock reads the packages a lockfile pins, one entry per name@version, for the dependency advisory check.
// The caller finds the lockfile and reads the files; lockfiles are untrusted, so size and nesting are bounded and a
// lockfile that cannot be read is an error, never an empty list.
package depslock

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/servicecallsservice"
)

const (
	maxLockfileBytes = 128 << 20
	// Real lockfiles nest inline maps two deep and install paths a few dozen deep; reading either costs the square of
	// its depth.
	maxFlowDepth    = 64
	maxInstallDepth = 512
)

// Request names one lockfile and everything outside its text that changes how it reads.
type Request struct {
	// Format is npm, pnpm, yarn, cargo, deno or bun.
	Format string `json:"format"`
	Text   string `json:"text"`
	// Name is the lockfile's file name, Root the folder that holds it.
	Name string `json:"name"`
	Root string `json:"root"`
	// DefaultRegistry says no setting on this machine replaces the public npm registry (deno and bun).
	DefaultRegistry bool `json:"defaultRegistry"`
	// Registries decide which entries are private; the zero value knows the public registries only.
	Registries Registries `json:"registries"`
	// Manifest is the package.json beside a yarn.lock, when it could be read.
	Manifest json.RawMessage `json:"manifest"`
}

type declaration struct {
	Directory string `json:"directory"`
	Name      string `json:"name"`
}

// declarationList is shared by the peer variants of one pnpm package, which must not repeat it.
type declarationList struct{ items []declaration }

// Package is one identity a lockfile pins. Name and Version keep the lockfile's own JSON value, which npm does not
// require to be a string.
type Package struct {
	Name                   json.RawMessage `json:"name"`
	Version                json.RawMessage `json:"version"`
	Ecosystem              string          `json:"ecosystem,omitempty"`
	Line                   int             `json:"line"`
	Direct                 bool            `json:"direct"`
	Dev                    bool            `json:"dev"`
	Patched                *bool           `json:"patched,omitempty"`
	ProductionReachability string          `json:"productionReachability,omitempty"`
	Declarations           []declaration   `json:"declarations"`
	// Traces are positions in Result.Traces.
	Traces []int `json:"traces,omitempty"`

	identity string
	declared *declarationList
}

// Trace is one installed copy and the copy that depends on it (-1 for a manifest's own dependency). Chains share their
// beginnings, so they travel as a table.
type Trace struct {
	Project  string `json:"project"`
	Location string `json:"location"`
	Identity string `json:"identity"`
	Previous int    `json:"previous"`
}

type skippedIdentities struct {
	// JSR and URL are the deno.lock entries outside npm; Other counts Cargo, Bun and Deno identities that are not public
	// registry releases, and npm, pnpm and Yarn entries whose source could not be told.
	JSR   int `json:"jsr"`
	URL   int `json:"url"`
	Other int `json:"other"`
	// OnPurpose counts the npm, pnpm and Yarn identities that are never sent: git, URLs, tarballs and private registries.
	OnPurpose int `json:"onPurpose"`
}

// Result is the answer for one lockfile.
type Result struct {
	// InvalidJSON asks the caller for JavaScript's own syntax error, which names the position as users know it.
	InvalidJSON bool              `json:"invalidJson,omitempty"`
	Packages    []*Package        `json:"packages"`
	Traces      []Trace           `json:"traces"`
	Skipped     skippedIdentities `json:"skipped"`
}

var errInvalidJSON = errors.New("the lockfile is not valid JSON")

// Read lists the packages of one lockfile.
func Read(request Request) (Result, error) {
	if len(request.Text) > maxLockfileBytes {
		return Result{}, fmt.Errorf("%s is larger than %d MiB; its packages were not checked.", request.Name, maxLockfileBytes>>20)
	}
	collected := &collection{registries: request.Registries, skipped: map[string]bool{}, byIdentity: map[string]*Package{}, result: Result{Packages: []*Package{}, Traces: []Trace{}}}
	var err error
	switch request.Format {
	case "npm":
		err = collected.readNpm(request)
	case "pnpm":
		err = collected.readPnpm(request)
	case "yarn":
		err = collected.readYarn(request)
	case "cargo":
		err = collected.readCargo(request)
	case "deno":
		err = collected.readDeno(request)
	case "bun":
		err = collected.readBun(request)
	default:
		err = errors.New("unknown lockfile format")
	}
	if errors.Is(err, errInvalidJSON) {
		return Result{InvalidJSON: true, Packages: []*Package{}, Traces: []Trace{}}, nil
	}
	if errors.Is(err, jskit.ErrJSONTooDeep) {
		return Result{}, fmt.Errorf("%s %w; its packages were not checked.", request.Name, err)
	}
	if err != nil {
		return Result{}, err
	}
	return collected.result, nil
}

type collection struct {
	byIdentity map[string]*Package
	result     Result
	registries Registries
	skipped    map[string]bool
}

// keeps says whether an entry from this source is looked up, counting each identity from outside once.
func (collected *collection) keeps(from source, identity string) bool {
	if (from == fromOutside || from == fromUnresolved) && !collected.skipped[identity] {
		collected.skipped[identity] = true
		if from == fromOutside {
			collected.result.Skipped.OnPurpose++
		} else {
			collected.result.Skipped.Other++
		}
	}
	return from == fromRegistry
}

// add merges the occurrences of one name@version: it is development-only and patched only when all of them are.
func (collected *collection) add(entry *Package) {
	known, found := collected.byIdentity[entry.identity]
	if !found {
		collected.byIdentity[entry.identity] = entry
		collected.result.Packages = append(collected.result.Packages, entry)
		return
	}
	known.Dev = known.Dev && entry.Dev
	if isTrue(known.Patched) || isTrue(entry.Patched) {
		patched := isTrue(known.Patched) && isTrue(entry.Patched)
		known.Patched = &patched
	}
	known.Traces = append(known.Traces, entry.Traces...)
	if known.declared == nil || known.declared != entry.declared {
		known.Declarations = append(known.Declarations, entry.Declarations...)
		known.declared = nil
	}
	known.Direct = known.Direct || entry.Direct
}

func isTrue(flag *bool) bool { return flag != nil && *flag }

// pinned is a package whose name and version are strings.
func pinned(name, version string, line int) *Package {
	return &Package{Name: rawJSON(name), Version: rawJSON(version), Line: line, identity: name + "@" + version, Declarations: []declaration{}}
}

// rawJSON is JSON.stringify of a value JSON.parse returned.
func rawJSON(value any) json.RawMessage {
	switch typed := value.(type) {
	case object:
		members := []byte{'{'}
		typed.Each(func(key string, item any) {
			if len(members) > 1 {
				members = append(members, ',')
			}
			members = append(append(append(members, rawJSON(key)...), ':'), rawJSON(item)...)
		})
		return append(members, '}')
	case []any:
		items := []byte{'['}
		for index, item := range typed {
			if index > 0 {
				items = append(items, ',')
			}
			items = append(items, rawJSON(item)...)
		}
		return append(items, ']')
	}
	return json.RawMessage(jskit.JSONStringify(value))
}

type object = *jskit.Map[string, any]

func parseJSON(text string) (any, error) {
	value, err := jskit.JSONParse(text)
	if errors.Is(err, jskit.ErrJSONTooDeep) {
		return nil, err
	}
	if err != nil {
		return nil, errInvalidJSON
	}
	return value, nil
}

func field(value any, key string) (any, bool) {
	record, ok := value.(object)
	if !ok || record == nil {
		return nil, false
	}
	return record.Get(key)
}

func member(value any, key string) any {
	found, _ := field(value, key)
	return found
}

func truthy(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case string:
		return typed != ""
	}
	return true
}

// text is `${value}` for a value JSON.parse returned.
func text(value any) string {
	switch typed := value.(type) {
	case nil:
		return "null"
	case bool:
		return fmt.Sprint(typed)
	case float64:
		return jskit.NumberToString(typed)
	case string:
		return typed
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			if item != nil {
				parts[index] = text(item)
			}
		}
		return strings.Join(parts, ",")
	}
	return "[object Object]"
}

// entries is Object.entries(value ?? {}), which also lists the characters of a string and the items of an array.
func entries(value any) (keys []string, values []any) {
	switch typed := value.(type) {
	case object:
		typed.Each(func(key string, item any) {
			keys = append(keys, key)
			values = append(values, item)
		})
	case []any:
		for index, item := range typed {
			keys = append(keys, fmt.Sprint(index))
			values = append(values, item)
		}
	case string:
		for index, character := range []rune(typed) {
			keys = append(keys, fmt.Sprint(index))
			values = append(values, string(character))
		}
	}
	return keys, values
}

const (
	// jsSpace is the members of JavaScript's `\s`, and jsDot what its `.` matches.
	jsSpace = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`
	jsDot   = `[^\n\r\x{2028}\x{2029}]`
)

// pattern compiles a JavaScript expression written with \s, \S and `.`; inside a class only jsSpace itself is used.
func pattern(source string) *regexp.Regexp {
	return regexp.MustCompile(strings.NewReplacer(`\s`, "["+jsSpace+"]", `\S`, "[^"+jsSpace+"]", `.`+"*", jsDot+"*", `.`+"+", jsDot+"+").Replace(source))
}

var lineBreak = regexp.MustCompile(`\r?\n`)

func splitLines(content string) []string { return lineBreak.Split(content, -1) }

// lineIndex maps each captured key to the first line that names it.
func lineIndex(content string, expression *regexp.Regexp) map[string]int {
	lines := map[string]int{}
	for index, line := range splitLines(content) {
		if match := expression.FindStringSubmatch(line); match != nil {
			if _, found := lines[match[1]]; !found {
				lines[match[1]] = index + 1
			}
		}
	}
	return lines
}

func lineOf(lines map[string]int, key string) int {
	if line, found := lines[key]; found {
		return line
	}
	return 1
}

func validVersion(version string) bool { return servicecallsservice.SemverValid(version) }

// Versions that are not registry releases cannot be looked up in the advisory database.
var nonRegistryVersion = regexp.MustCompile(`^(?:link|file|workspace|portal|patch|git|github|gitlab|bitbucket|gist|ssh|https?):|^git[+@]`)
