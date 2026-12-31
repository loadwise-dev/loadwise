package engine

import (
	"encoding/json"
	"fmt"
	"runtime/debug"
	"sort"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A scan kind is a scan that is not a program job: the maintainability scan, the markup scans and the security
// project-file scan. Each kind lives in its own files of this package and registers a handler from its init function:
//
//	func init() { RegisterScanKind(ScanKind{Name: "maint", Handler: runMaint}) }
//
// A caller (the check planner, or Node for the database and evidence commands) sends {kind, payload} in Request.Scans;
// the engine answers each with one "scan" reply that carries the handler's result and the notes the scan made.

// ScanKind is one kind of scan the engine answers.
type ScanKind struct {
	// Name is the Kind of the ScanRequest.
	Name string
	// UsesGit says the handler may run git (scanservice.RequireGit): the maint and files kinds.
	UsesGit bool
	// Handler answers one request of the kind. A returned error, or a panic, becomes an "error" reply for the scan.
	Handler func(run *KindRun, payload json.RawMessage) (result any, err error)
}

// KindRun is what a handler works with.
type KindRun struct {
	Request *protocol.Request
	// Scan is the scan of this kind alone. Its file system records no job inputs, and a note made through it
	// (rule.ProgramOfFS(run.FS).Note, or Program.Note) is part of the reply.
	Scan *rule.Scan
	// FS is Scan.FS: the disk, read once per file, with the failure codes of rule.ReadFileOrFailure.
	FS vfs.FS
	// Program carries the notes of the scan and is what rule.ProgramOfFS(FS) returns; it has no compiler program.
	Program *rule.Program
	parses  *sharedParses
}

var (
	scanKindsMutex sync.Mutex
	scanKinds      = map[string]ScanKind{}
)

// RegisterScanKind adds a kind. Two kinds of one name are a programming error.
func RegisterScanKind(kind ScanKind) {
	scanKindsMutex.Lock()
	defer scanKindsMutex.Unlock()
	if kind.Name == "" || kind.Handler == nil {
		panic("engine.RegisterScanKind: a scan kind needs a name and a handler")
	}
	if _, taken := scanKinds[kind.Name]; taken {
		panic(fmt.Sprintf("engine.RegisterScanKind: the scan kind %q is registered twice", kind.Name))
	}
	scanKinds[kind.Name] = kind
}

// ScanKinds lists the registered kinds, sorted, for the hello reply.
func ScanKinds() []string {
	scanKindsMutex.Lock()
	defer scanKindsMutex.Unlock()
	names := make([]string, 0, len(scanKinds))
	for name := range scanKinds {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func scanKindNamed(name string) (ScanKind, bool) {
	scanKindsMutex.Lock()
	defer scanKindsMutex.Unlock()
	kind, found := scanKinds[name]
	return kind, found
}

// kindFS is the file system of one kind scan. Rules that receive only a file system print their notes through
// rule.ProgramOfFS; for a kind scan the program is the one that collects its notes.
type kindFS struct {
	*scanFS
	program *rule.Program
}

// LoadwiseProgram lets rule.ProgramOfFS find the note collector of the scan.
func (fileSystem *kindFS) LoadwiseProgram() *rule.Program {
	return fileSystem.program
}

// runScanKind answers one ScanRequest. As for a job, a failure the TypeScript engine would throw becomes an error reply
// instead of stopping the process.
func (r *scanRun) runScanKind(scanRequest *protocol.ScanRequest) (reply *protocol.Reply) {
	failure := func(message string, stack []string) *protocol.Reply {
		return &protocol.Reply{Kind: "error", Scan: scanRequest.Kind, Message: message, Stderr: stack}
	}
	kind, found := scanKindNamed(scanRequest.Kind)
	if !found {
		return failure(fmt.Sprintf("this engine has no %q scan; rebuild the engine", scanRequest.Kind), nil)
	}
	shared := r.fs.sibling()
	scan := r.newScan(r.request, shared)
	program := &rule.Program{Scan: scan, FS: shared}
	fileSystem := &kindFS{scanFS: shared, program: program}
	scan.FS = fileSystem
	run := &KindRun{Request: r.request, Scan: scan, FS: fileSystem, Program: program, parses: r.parses}
	defer func() {
		if recovered := recover(); recovered != nil {
			reply = r.withNotes(failure(fmt.Sprintf("the Go engine failed on the %s scan: %v", kind.Name, recovered), []string{string(debug.Stack())}), program.TakeKeyedNotes())
		}
	}()
	if kind.UsesGit {
		defer scanservice.EnableGit()()
	}
	result, err := kind.Handler(run, scanRequest.Payload)
	if err != nil {
		return r.withNotes(failure(err.Error(), nil), program.TakeKeyedNotes())
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return r.withNotes(failure("the Go engine could not encode the "+kind.Name+" result: "+err.Error(), nil), program.TakeKeyedNotes())
	}
	return r.withNotes(&protocol.Reply{Kind: "scan", Scan: kind.Name, Result: encoded}, program.TakeKeyedNotes())
}
