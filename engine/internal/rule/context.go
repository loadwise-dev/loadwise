package rule

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Scan is what every program of one engine request shares.
type Scan struct {
	// CurrentDirectory is Node's process.cwd(), with forward slashes; findings report files relative to it.
	CurrentDirectory string
	// FS is the scan's file system. Rules read through Program.FS or Context.FS instead, which record what a program
	// depended on.
	FS vfs.FS
	// Policy is the project policy of the request.
	Policy *Policy
	// ReviewFixes is reviewFixesRequested() of lib/shared/fix/review-fix-mode.ts.
	ReviewFixes bool
	// Snapshot is the database schema snapshot of the request, as Node sent it; nil without one. The schema unit
	// parses it once per scan (Key.InScan).
	Snapshot json.RawMessage
	// SQLParser says whether the PostgreSQL parser is loaded on the Node side.
	SQLParser bool
	// ReliabilityRules holds the rule ids the registry files under reliability, for sourcePillarOf.
	ReliabilityRules map[string]bool

	// OnlyUnits and OnlyRules limit the run for the parity harness; nil means everything.
	OnlyUnits map[string]bool
	OnlyRules map[string]bool

	state sync.Map
}

// Program is one planned program as rules see it. One goroutine analyses a program, file after file in input order,
// with one type checker, as the TypeScript engine does.
type Program struct {
	Scan    *Scan
	TS      *compiler.Program
	Checker *checker.Checker
	Options *core.CompilerOptions
	// FS records every file and folder the program's analysis reads, for the job outcome cache. Rules must read the
	// disk through it.
	FS vfs.FS
	// Index is the job's place in the scan plan.
	Index int
	notes []string
	state map[any]any
}

// Note prints a line on stderr of the scan, as console.error does in a worker thread. Node prints each distinct line
// once and in job order.
func (p *Program) Note(line string) {
	p.notes = append(p.notes, line)
}

// NoteCount is how many notes the program holds, which places a later note among them.
func (p *Program) NoteCount() int {
	return len(p.notes)
}

// TakeNotes returns and clears the notes, for the engine's reply.
func (p *Program) TakeNotes() []string {
	notes := p.notes
	p.notes = nil
	return notes
}

// Reporter builds and records a finding for an analyzer's `context.report(node, ruleId, message, contextualReason,
// details)`. Each analyzer installs its own, since each attaches different context.
type Reporter func(context *Context, node *ast.Node, ruleID string, message string, contextualReason string, details *Object)

// Context is one source file under one analyzer. It belongs to one goroutine.
type Context struct {
	Scan *Scan
	// Program and Checker are nil when a standalone entry runs on a file outside every program.
	Program *Program
	Checker *checker.Checker
	File    *ast.SourceFile
	// Text is sourceFile.text.
	Text string
	// Pillar is the analyzer that is running.
	Pillar   string
	Reporter Reporter

	findings      []*Finding
	newlineStarts []int
	state         map[any]any
	guards        map[*Entry]bool
}

func NewContext(scan *Scan, program *Program, file *ast.SourceFile, pillar string) *Context {
	context := &Context{Scan: scan, Program: program, File: file, Text: file.Text(), Pillar: pillar}
	if program != nil {
		context.Checker = program.Checker
	}
	return context
}

// FileName is sourceFile.fileName: absolute, with forward slashes.
func (c *Context) FileName() string {
	return c.File.FileName()
}

// FS is the file system rules read the disk through; see Program.FS.
func (c *Context) FS() vfs.FS {
	if c.Program != nil {
		return c.Program.FS
	}
	return c.Scan.FS
}

// Start is node.getStart(sourceFile).
func (c *Context) Start(node *ast.Node) int {
	return tsx.Start(c.File, node)
}

// NodeText is node.getText(sourceFile).
func (c *Context) NodeText(node *ast.Node) string {
	return tsx.Text(c.File, node)
}

// LineAndColumn is the one-based line and column findings report for an offset: lines break at \n only and columns
// count UTF-16 code units (lib/performance/analysis/source-lines.ts newlineLineAndCharacter, plus one).
func (c *Context) LineAndColumn(position int) (line int, column int) {
	if c.newlineStarts == nil {
		c.newlineStarts = tsx.NewlineStarts(c.Text)
	}
	index := tsx.LineIndex(c.newlineStarts, position)
	return index + 1, tsx.UTF16Len(c.Text[c.newlineStarts[index]:position]) + 1
}

// Report is `context.report(node, ruleId, message, contextualReason, details)` of the analyzer that is running. Pass
// "" for no contextual reason and nil for no details.
func (c *Context) Report(node *ast.Node, ruleID string, message string, contextualReason string, details *Object) {
	c.Reporter(c, node, ruleID, message, contextualReason, details)
}

// Emit records a finding the rule built itself, for analyzers whose rules return finding objects.
func (c *Context) Emit(finding *Finding) {
	c.findings = append(c.findings, finding)
}

// Findings returns what the analyzer recorded for the file, in the order it was recorded.
func (c *Context) Findings() []*Finding {
	return c.findings
}

// SetFindings replaces the recorded findings, for an analyzer step that maps or filters them.
func (c *Context) SetFindings(findings []*Finding) {
	c.findings = findings
}

// Enabled reports whether the entry runs on this file: its unit is selected, it can run without a program when
// there is none, and its guard, evaluated once per file, accepts the file.
func (c *Context) Enabled(entry *Entry) bool {
	if c.Scan.OnlyUnits != nil && !c.Scan.OnlyUnits[entry.Unit] {
		return false
	}
	if c.Program == nil && !entry.Standalone {
		return false
	}
	if entry.Guard == nil {
		return true
	}
	if known, ok := c.guards[entry]; ok {
		return known
	}
	enabled := entry.Guard(c)
	if c.guards == nil {
		c.guards = map[*Entry]bool{}
	}
	c.guards[entry] = enabled
	return enabled
}

// StrictNullChecks is `Boolean(compilerOptions.strictNullChecks ?? compilerOptions.strict)`.
func (c *Context) StrictNullChecks() bool {
	options := c.Program.Options
	if options.StrictNullChecks != core.TSUnknown {
		return options.StrictNullChecks == core.TSTrue
	}
	return options.Strict == core.TSTrue
}

// RelativeToWorkingDirectory is relativeToWorkingDirectory(fileName) of lib/shared/system/posix-path.ts.
func (s *Scan) RelativeToWorkingDirectory(fileName string) string {
	return RelativePosix(s.CurrentDirectory, fileName)
}

// RelativePosix is path.relative(from, to) with forward slashes, for absolute paths on one drive. Windows compares
// path segments without regard to case, as Node's path.win32.relative does.
func RelativePosix(from string, to string) string {
	fromParts := splitPath(from)
	toParts := splitPath(to)
	caseInsensitive := len(from) > 1 && from[1] == ':'
	same := func(left string, right string) bool {
		if caseInsensitive {
			return strings.EqualFold(left, right)
		}
		return left == right
	}
	if caseInsensitive && (len(fromParts) == 0 || len(toParts) == 0 || !same(fromParts[0], toParts[0])) {
		return strings.ReplaceAll(to, "\\", "/")
	}
	shared := 0
	for shared < len(fromParts) && shared < len(toParts) && same(fromParts[shared], toParts[shared]) {
		shared++
	}
	parts := make([]string, 0, len(fromParts)-shared+len(toParts)-shared)
	for range fromParts[shared:] {
		parts = append(parts, "..")
	}
	parts = append(parts, toParts[shared:]...)
	return strings.Join(parts, "/")
}

func splitPath(path string) []string {
	var parts []string
	for _, part := range strings.FieldsFunc(path, func(character rune) bool { return character == '/' || character == '\\' }) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// Allowed drops the findings a request limited to some rules did not ask for.
func (s *Scan) Allowed(findings []*Finding) []*Finding {
	if s.OnlyRules == nil {
		return findings
	}
	kept := findings[:0:0]
	for _, finding := range findings {
		if s.OnlyRules[finding.RuleID()] {
			kept = append(kept, finding)
		}
	}
	return kept
}

// RunNode calls every entry of a node hook in dispatch order.
func (c *Context) RunNode(hook Hook, node *ast.Node) {
	for _, entry := range Entries(hook) {
		if c.Enabled(entry) {
			entry.Node(c, node)
		}
	}
}

// RunFile calls every entry of a file hook in dispatch order.
func (c *Context) RunFile(hook Hook) {
	for _, entry := range Entries(hook) {
		if c.Enabled(entry) {
			entry.File(c)
		}
	}
}

// HasEntries reports whether any entry is registered on the hook, so an analyzer can skip a walk nobody listens to.
func HasEntries(hook Hook) bool {
	return len(Entries(hook)) > 0
}
