package rule

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Scan is what every program of one engine request shares.
type Scan struct {
	// CurrentDirectory is Node's process.cwd(), with forward slashes; findings report files relative to it.
	CurrentDirectory string
	// CheckedDirectory is the folder the run checks, with forward slashes: what a finding depends on, wherever the
	// command was started. "" when the request does not say.
	CheckedDirectory string
	// ProgramCount lets rules skip cross-program caches when no other job can reuse them.
	ProgramCount int
	// Functions is the optional function index shared by this check's requests.
	Functions *functioncache.Index `json:"-"`
	// SharesDiskAnswers: no program's outcome is stored by itself, so what one program worked out from the disk may
	// answer for the others, whose own record of inputs then lacks those reads.
	SharesDiskAnswers bool
	// FS is the scan's file system. Rules read through Program.FS or Context.FS instead, which record what a program
	// depended on.
	FS vfs.FS
	// Policy is the project policy of the request.
	Policy *Policy
	// ReviewFixes is reviewFixesRequested() of lib/shared/fix/review-fix-mode.ts.
	ReviewFixes bool
	// Snapshot is the database schema snapshot of the request; nil without one. The schema unit parses it once per scan
	// (Key.InScan).
	Snapshot json.RawMessage
	// SQLParser says whether SQL rules may use the PostgreSQL parser.
	SQLParser bool
	// ReliabilityRules holds the rule ids the registry files under reliability, for sourcePillarOf.
	ReliabilityRules map[string]bool

	// OnlyUnits and OnlyRules limit the run for the parity harness; nil means everything.
	OnlyUnits map[string]bool
	OnlyRules map[string]bool
	// SkipRules are the rules the request leaves unrun, and SkippedEntries the entries that can report nothing else
	// (see Skip). Nil runs every rule.
	SkipRules      map[string]bool
	ProofOnlyRules map[string]bool
	SkippedEntries map[*Entry]bool

	replayOf *Scan // A file-local selection uses the original scan caches.
	state    sync.Map
}

// ProofOnly allows a rule to bypass work that can only yield a hidden finding.
func (s *Scan) ProofOnly(ruleID string) bool {
	return s != nil && s.ProofOnlyRules[ruleID]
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
	Index     int
	notes     []Note
	claims    []any
	decisions map[string]string
	state     map[any]any
}

// Decide records what a program-wide cache computed from whichever file asked first, under the cache's key. The
// engine analyses a large program's files in shards, each with its own caches; when two shards decided a key
// differently, a shard's findings may depend on it, and the engine analyses the program again whole.
func (p *Program) Decide(key string, value string) {
	if _, decided := p.decisions[key]; decided {
		return
	}
	if p.decisions == nil {
		p.decisions = map[string]string{}
	}
	p.decisions[key] = value
}

// Decisions are the values Decide recorded, by key.
func (p *Program) Decisions() map[string]string {
	return p.decisions
}

// Claim records that the file being analysed claimed key, for a rule where only the first file in input order to
// reach something reports it (Finding.Claim). The rule keeps its own record of claims within the program; when the
// engine analyses a program's files in shards, each shard has its own, and the engine drops a claimed finding when an
// earlier file claimed the same key.
func (p *Program) Claim(key any) {
	p.claims = append(p.claims, key)
}

// TakeClaims returns and clears the keys claimed since the previous call.
func (p *Program) TakeClaims() []any {
	claims := p.claims
	p.claims = nil
	return claims
}

// Note is one line a program prints on stderr. Key is empty for a plain Note and names the cause for NoteOnce, so that
// Node can print each key once across all jobs (noteOnce of lib/shared/reporting/coverage-notes.ts).
type Note struct {
	Key  string
	Line string
}

// Note prints a line on stderr of the scan, as console.error does in a worker thread. Lines print in job order.
func (p *Program) Note(line string) {
	p.notes = append(p.notes, Note{Line: line})
}

// NoteOnce is noteOnce(key, line): the line is printed once per key. The program keeps the first line of a key and
// Node drops later ones across jobs with its own set. The key is not empty.
func (p *Program) NoteOnce(key string, line string) {
	if key == "" {
		panic("rule.Program.NoteOnce: the key is empty")
	}
	if !p.HasNote(key) {
		p.notes = append(p.notes, Note{Key: key, Line: line})
	}
}

// HasNote checks the notes still held by the program, excluding any taken for shard merging.
func (p *Program) HasNote(key string) bool {
	for _, note := range p.notes {
		if note.Key == key {
			return true
		}
	}
	return false
}

// AddNotes appends notes another program took, as if they had been made here.
func (p *Program) AddNotes(notes []Note) {
	for _, note := range notes {
		if note.Key == "" {
			p.Note(note.Line)
		} else {
			p.NoteOnce(note.Key, note.Line)
		}
	}
}

// NoteCount is how many notes the program holds, which places a later note among them.
func (p *Program) NoteCount() int {
	return len(p.notes)
}

// TakeNotes returns and clears the notes as plain lines, in the order they were made.
func (p *Program) TakeNotes() []string {
	notes := p.TakeKeyedNotes()
	if notes == nil {
		return nil
	}
	lines := make([]string, len(notes))
	for index, note := range notes {
		lines[index] = note.Line
	}
	return lines
}

// TakeKeyedNotes returns and clears the notes with their keys, for the engine's reply (`[key, line]` pairs).
func (p *Program) TakeKeyedNotes() []Note {
	notes := p.notes
	p.notes = nil
	return notes
}

// TakeNotesSince returns and removes the notes made after NoteCount returned mark, for the engine to place a file's
// notes when it merges the shards of a program.
func (p *Program) TakeNotesSince(mark int) []Note {
	if mark >= len(p.notes) {
		return nil
	}
	notes := slices.Clone(p.notes[mark:])
	p.notes = p.notes[:mark]
	return notes
}

// Report is what one `context.report(node, ruleId, message, contextualReason, details)` call passes: an empty
// ContextualReason and a nil Details are left out.
type Report struct {
	Node             *ast.Node
	RuleID           string
	Message          string
	ContextualReason string
	Details          *Object
}

// Reporter builds and records a finding for an analyzer's Report. Each analyzer installs its own, since each attaches
// different context.
type Reporter func(context *Context, report Report)

// Context is one source file under one analyzer. It belongs to one goroutine.
type Context struct {
	// Unshown are the entries whose findings a default report hides in this file; an analyzer sets it before its walk.
	Unshown map[*Entry]bool
	Scan    *Scan
	// Program and Checker are nil when a standalone entry runs on a file outside every program.
	Program *Program
	Checker *checker.Checker
	File    *ast.SourceFile
	// Text is sourceFile.text.
	Text string
	// ReportedAs is the explicit file argument of a direct call, independent of the compiler path.
	ReportedAs string
	// Pillar is the analyzer that is running.
	Pillar   string
	Reporter Reporter

	findings      []*Finding
	newlineStarts []int
	state         map[any]any
	guards        map[*Entry]bool
	nodeEntries   map[Hook][]*Entry
	analyzer      any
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
// count UTF-16 code units.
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
	c.Reporter(c, Report{Node: node, RuleID: ruleID, Message: message, ContextualReason: contextualReason, Details: details})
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

// Enabled reports whether the entry runs on this file: its unit is selected, the scan does not skip it, it can run
// without a program when there is none, and its guard, evaluated once per file, accepts the file.
func (c *Context) Enabled(entry *Entry) bool {
	return !c.Scan.SkippedEntries[entry] && !c.Unshown[entry] && c.Applies(entry)
}

// Applies reports whether the entry would run on this file if the scan skipped no rules. Coverage decisions use it,
// so a skipped rule never hides a file the full scan would report as unchecked.
func (c *Context) Applies(entry *Entry) bool {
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
	// Source files usually share the working directory's exact spelling. Only
	// strip whole segments, and leave repeated separators to the general case.
	prefix := strings.TrimRight(from, "/\\")
	if rest, ok := strings.CutPrefix(to, prefix); ok && (rest == "" || rest[0] == '/' || rest[0] == '\\') {
		relative := strings.ReplaceAll(strings.Trim(rest, "/\\"), "\\", "/")
		if !strings.Contains(relative, "//") {
			return relative
		}
	}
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
	return strings.FieldsFunc(path, func(character rune) bool { return character == '/' || character == '\\' })
}

// Allowed drops the findings of rules the request skips or, when it is limited to some rules, did not ask for.
func (s *Scan) Allowed(findings []*Finding) []*Finding {
	if s.OnlyRules == nil && s.SkipRules == nil {
		return findings
	}
	kept := findings[:0:0]
	for _, finding := range findings {
		ruleID := finding.RuleID()
		if (s.OnlyRules == nil || s.OnlyRules[ruleID]) && !s.SkipRules[ruleID] {
			kept = append(kept, finding)
		}
	}
	return kept
}

// Skip sets the rules the scan leaves unrun, and with them the entries that can report nothing else. An entry that
// lists no rules may feed other entries, so it always runs. Verify must have succeeded.
func (s *Scan) Skip(ruleIDs []string) {
	if len(ruleIDs) == 0 {
		s.SkipRules, s.SkippedEntries = nil, nil
		return
	}
	s.SkipRules = make(map[string]bool, len(ruleIDs))
	for _, ruleID := range ruleIDs {
		s.SkipRules[ruleID] = true
	}
	s.SkippedEntries = map[*Entry]bool{}
	for _, hookEntries := range ordered {
		for _, entry := range hookEntries {
			if len(entry.Rules) > 0 && !slices.ContainsFunc(entry.Rules, func(ruleID string) bool { return !s.SkipRules[ruleID] }) {
				s.SkippedEntries[entry] = true
			}
		}
	}
}

// RunNode calls every entry of a node hook in dispatch order.
func (c *Context) RunNode(hook Hook, node *ast.Node) {
	if active, known := c.nodeEntries[hook]; known {
		for _, entry := range active {
			entry.Node(c, node)
		}
		return
	}
	// Run the first node in order: a guard can observe state left by an earlier entry.
	// The scan filters and guard verdicts are fixed for the rest of this file.
	entries := Entries(hook)
	if len(entries) == 0 {
		return
	}
	active := make([]*Entry, 0, len(entries))
	for _, entry := range entries {
		if c.Enabled(entry) {
			active = append(active, entry)
			entry.Node(c, node)
		}
	}
	if c.nodeEntries == nil {
		c.nodeEntries = make(map[Hook][]*Entry)
	}
	c.nodeEntries[hook] = active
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
