// Package golden reads the recordings the JavaScript finisher's capture hook writes, so tests can feed a Go stage the
// exact arguments a JavaScript stage received and compare what both produce.
//
// A recording run is a folder per `loadwise check` invocation: <run>/calls/<pid>/process.json and
// <run>/calls/<pid>/<seq>-<function>.json.gz, beside <run>/stdout.txt, <run>/stderr.txt and <run>/meta.json.
// Values that JSON cannot hold arrive tagged; Decode turns them into the Go types below.
package golden

import (
	"compress/gzip"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// RootVariable names the folder that holds recordings as <repo>/<mode>/...; tests that need them skip without it.
const RootVariable = "LOADWISE_FINISH_GOLDEN"

// Map is a recorded JavaScript Map. Elided is the size of one too large to record, whose entries are absent.
type Map struct {
	Entries [][2]jsv.Value
	Elided  int
}

// Get returns the value of a string key.
func (m *Map) Get(key string) (jsv.Value, bool) {
	for _, entry := range m.Entries {
		if entry[0] == key {
			return entry[1], true
		}
	}
	return nil, false
}

// Set is a recorded JavaScript Set.
type Set struct {
	Items  []jsv.Value
	Elided int
}

// Func is a recorded function argument: the start of its source.
type Func struct{ Source string }

// Settings is a recorded LoadwiseSettings: the config chain it was made from, outermost first.
type Settings struct{ Input *jsv.Object }

// Tag is any other tagged value ($re, $date, $error, $node, $cycle, $big, $symbol), kept as recorded.
type Tag struct {
	Name  string
	Value jsv.Value
}

// Call is one recorded call of a finisher stage.
type Call struct {
	Name     string
	Seq      int
	Parent   int
	Cwd      string
	Args     []jsv.Value
	After    []jsv.Value
	Returned jsv.Value
	Thrown   string
	// PrintCalls holds, per function argument index, the arguments of each call the stage made to it.
	PrintCalls map[int][][]jsv.Value
	Stdout     string
	Stderr     string
}

// Process is one Node process of a recording run.
type Process struct {
	PID   string
	Argv  []string
	Cwd   string
	Env   map[string]string
	Calls []*Call
}

// Run is one recorded `loadwise check`.
type Run struct {
	Dir       string
	Args      []string
	Cwd       string
	Exit      int
	Stdout    string
	Stderr    string
	Processes []*Process
}

// Root returns the recordings folder from RootVariable, or "" when it is unset.
func Root() string { return os.Getenv(RootVariable) }

// Runs lists the recording runs under root as "<repo>/<mode>" names, sorted.
func Runs(root string) ([]string, error) {
	metas, err := filepath.Glob(filepath.Join(root, "*", "*", "meta.json"))
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(metas))
	for _, meta := range metas {
		mode := filepath.Dir(meta)
		names = append(names, filepath.Base(filepath.Dir(mode))+"/"+filepath.Base(mode))
	}
	sort.Strings(names)
	return names, nil
}

// LoadRun reads a recording run folder.
func LoadRun(dir string) (*Run, error) {
	run := &Run{Dir: dir}
	meta, err := readJSON(filepath.Join(dir, "meta.json"))
	if err != nil {
		return nil, err
	}
	if object, ok := meta.(*jsv.Object); ok {
		run.Args = stringList(object.Get("args"))
		run.Cwd = object.Str("cwd")
		if exit, ok := object.Int("exit"); ok {
			run.Exit = exit
		}
	}
	stdout, err := os.ReadFile(filepath.Join(dir, "stdout.txt"))
	if err != nil {
		return nil, err
	}
	run.Stdout = string(stdout)
	stderr, _ := os.ReadFile(filepath.Join(dir, "stderr.txt"))
	run.Stderr = string(stderr)
	pids, err := os.ReadDir(filepath.Join(dir, "calls"))
	if err != nil {
		return nil, err
	}
	for _, pid := range pids {
		if !pid.IsDir() {
			continue
		}
		process, err := loadProcess(filepath.Join(dir, "calls", pid.Name()))
		if err != nil {
			return nil, err
		}
		run.Processes = append(run.Processes, process)
	}
	return run, nil
}

func loadProcess(dir string) (*Process, error) {
	process := &Process{PID: filepath.Base(dir), Env: map[string]string{}}
	info, err := readJSON(filepath.Join(dir, "process.json"))
	if err != nil {
		return nil, err
	}
	if object, ok := info.(*jsv.Object); ok {
		process.Argv = stringList(object.Get("argv"))
		process.Cwd = object.Str("cwd")
		if env := object.Object("env"); env != nil {
			for _, member := range env.Members() {
				process.Env[member.Key], _ = member.Value.(string)
			}
		}
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.json.gz"))
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	for _, file := range files {
		call, err := LoadCall(file)
		if err != nil {
			return nil, err
		}
		process.Calls = append(process.Calls, call)
	}
	return process, nil
}

// Find returns the process's calls of the named stage ("shared/reporting/impact-levels.js#annotateImpact").
func (p *Process) Find(name string) []*Call {
	var calls []*Call
	for _, call := range p.Calls {
		if call.Name == name {
			calls = append(calls, call)
		}
	}
	return calls
}

// Calls returns every call of the named stage in the run, in process then sequence order.
func (r *Run) Calls(name string) []*Call {
	var calls []*Call
	for _, process := range r.Processes {
		calls = append(calls, process.Find(name)...)
	}
	return calls
}

// LoadCall reads one recorded call.
func LoadCall(file string) (*Call, error) {
	raw, err := readJSON(file)
	if err != nil {
		return nil, err
	}
	object, ok := raw.(*jsv.Object)
	if !ok {
		return nil, fmt.Errorf("%s: not an object", file)
	}
	call := &Call{
		Name:       object.Str("name"),
		Cwd:        object.Str("cwd"),
		Stdout:     object.Str("stdout"),
		Stderr:     object.Str("stderr"),
		Thrown:     object.Str("thrown"),
		PrintCalls: map[int][][]jsv.Value{},
	}
	call.Seq, _ = object.Int("seq")
	call.Parent, _ = object.Int("parent")
	call.Args = array(Decode(object.Get("args")))
	call.After = array(Decode(object.Get("after")))
	if object.Has("returned") {
		call.Returned = Decode(object.Get("returned"))
	} else {
		call.Returned = jsv.Undefined
	}
	if calls := object.Object("calls"); calls != nil {
		for _, member := range calls.Members() {
			index, _ := strconv.Atoi(member.Key)
			for _, arguments := range array(member.Value) {
				call.PrintCalls[index] = append(call.PrintCalls[index], array(Decode(arguments)))
			}
		}
	}
	return call, nil
}

func readJSON(file string) (jsv.Value, error) {
	handle, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	var reader io.Reader = handle
	if strings.HasSuffix(file, ".gz") {
		unzipped, err := gzip.NewReader(handle)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		defer unzipped.Close()
		reader = unzipped
	}
	text, err := io.ReadAll(reader)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	value, err := jsv.Parse(string(text))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return value, nil
}

// Decode replaces the capture hook's tagged objects with Undefined, NaN and the types of this package.
func Decode(value jsv.Value) jsv.Value {
	switch typed := value.(type) {
	case []any:
		decoded := make([]any, len(typed))
		for index, item := range typed {
			decoded[index] = Decode(item)
		}
		return decoded
	case *jsv.Object:
		if typed.Len() == 1 || (typed.Len() == 3 && typed.Has("$node")) {
			key := typed.Members()[0].Key
			if strings.HasPrefix(key, "$") {
				return decodeTag(key, typed)
			}
		}
		decoded := jsv.NewObject()
		for _, member := range typed.Members() {
			decoded.Set(member.Key, Decode(member.Value))
		}
		return decoded
	}
	return value
}

func decodeTag(key string, object *jsv.Object) jsv.Value {
	inner := object.Get(key)
	switch key {
	case "$undef":
		return jsv.Undefined
	case "$num":
		switch inner {
		case "NaN":
			return math.NaN()
		case "Infinity":
			return math.Inf(1)
		case "-Infinity":
			return math.Inf(-1)
		}
	case "$map":
		if elided, ok := inner.(*jsv.Object); ok {
			size, _ := elided.Int("elided")
			return &Map{Elided: size}
		}
		decoded := &Map{}
		for _, entry := range array(inner) {
			pair := array(entry)
			if len(pair) == 2 {
				decoded.Entries = append(decoded.Entries, [2]jsv.Value{Decode(pair[0]), Decode(pair[1])})
			}
		}
		return decoded
	case "$set":
		if elided, ok := inner.(*jsv.Object); ok {
			size, _ := elided.Int("elided")
			return &Set{Elided: size}
		}
		decoded := &Set{}
		for _, item := range array(inner) {
			decoded.Items = append(decoded.Items, Decode(item))
		}
		return decoded
	case "$fn":
		source, _ := inner.(string)
		return Func{Source: source}
	case "$settings":
		input, _ := Decode(inner).(*jsv.Object)
		return &Settings{Input: input}
	}
	return Tag{Name: key, Value: inner}
}

func array(value jsv.Value) []any {
	items, _ := value.([]any)
	return items
}

func stringList(value jsv.Value) []string {
	var texts []string
	for _, item := range array(value) {
		if text, ok := item.(string); ok {
			texts = append(texts, text)
		}
	}
	return texts
}
