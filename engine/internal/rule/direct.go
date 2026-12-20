package rule

import (
	"encoding/json"
	"fmt"
	"sort"
	"sync"
)

// A direct function is a rule function that a JavaScript test calls itself with the test's own inputs, rather than
// through the analyzer: checkDockerfile(text, path), checkSecrets(...), checkMarkup(document), scan(...). The goldens
// of such tests are recorded under the function's name, and the fixture runner replays each by name. A unit
// registers one DirectFunction per name it ports, from its init function, next to its Entry registrations.

// DirectCall is what the runner hands a direct function: the recorded call, restored on the replay file system.
type DirectCall struct {
	// Scan is the replay scan; Scan.CurrentDirectory is the recorded cwd and Scan.FS holds the recorded files.
	Scan *Scan
	// Program is the program the golden asked for, nil for a call without a type checker.
	Program *Program
	// Context is the file under test, nil when the golden has no target file or the function takes none.
	Context *Context
	// Entry is the golden's entry name, Checker its checker (perf, rel, sec, a11y, maint).
	Entry   string
	Checker string
	// Direct markup calls record dialect and offsets here instead of TypeScript options.
	Compiler       map[string]json.RawMessage
	OriginalTarget string
	// Root is the project directory, which can differ from Scan.CurrentDirectory.
	Root string
	// Target is the absolute path of the target file, ReportedAs the name the test passed for it ("" when the same).
	Target     string
	ReportedAs string
	// Files holds the recorded files by absolute path: disk-backed inputs and virtual scripts alike.
	Files map[string]string
	// Arguments is what the test passed besides the files, as the exporter recorded it (the golden's policy).
	Arguments map[string]json.RawMessage
}

// DirectFunction replays one call and returns the findings in the order the TypeScript function returns them. A
// replay it cannot perform returns Unsupported(reason).
type DirectFunction func(call *DirectCall) ([]*Finding, error)

// Direct registers one function.
type Direct struct {
	// Entry is the function's name as the golden records it (`checkDockerfile`), or `module.function`.
	Entry string
	// Checker is the golden's checker (perf, rel, sec, a11y, maint).
	Checker string
	// Unit is the porting unit that owns the function.
	Unit string
	// Rules lists rule ids that only this direct entry reports (so hello and the fixture harness select them).
	Rules []string
	Run   DirectFunction
}

// UnsupportedError says a golden cannot be replayed, and why. It is never a pass.
type UnsupportedError struct {
	Reason string
}

func (e UnsupportedError) Error() string {
	return e.Reason
}

// Unsupported is the error of a replay a direct function cannot perform.
func Unsupported(format string, arguments ...any) error {
	return UnsupportedError{Reason: fmt.Sprintf(format, arguments...)}
}

type directKey struct {
	checker string
	entry   string
}

var (
	directMutex sync.Mutex
	directs     = map[directKey]*Direct{}
)

// RegisterDirect adds direct functions. Call it from the init function of the package that ports them; a name
// registered twice for one checker panics.
func RegisterDirect(added ...Direct) {
	directMutex.Lock()
	defer directMutex.Unlock()
	for index := range added {
		direct := added[index]
		if direct.Entry == "" || direct.Checker == "" || direct.Unit == "" || direct.Run == nil {
			panic(fmt.Sprintf("rule.RegisterDirect: %q on %q needs an entry, a checker, a unit and a function", direct.Entry, direct.Checker))
		}
		key := directKey{checker: direct.Checker, entry: direct.Entry}
		if directs[key] != nil {
			panic(fmt.Sprintf("rule.RegisterDirect: %q is registered twice on %q", direct.Entry, direct.Checker))
		}
		directs[key] = &direct
	}
}

// DirectFor finds the function registered for a golden's entry, nil when no unit ported it (yet).
func DirectFor(checker string, entry string) *Direct {
	directMutex.Lock()
	defer directMutex.Unlock()
	return directs[directKey{checker: checker, entry: entry}]
}

// DirectEntries lists the registered names as `checker/entry`, sorted, for the harness's coverage report.
func DirectEntries() []string {
	directMutex.Lock()
	defer directMutex.Unlock()
	names := make([]string, 0, len(directs))
	for key := range directs {
		names = append(names, key.checker+"/"+key.entry)
	}
	sort.Strings(names)
	return names
}
