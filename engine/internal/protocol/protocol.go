// Package protocol is the contract between the Node CLI and the Go engine: one request on stdin, a stream of
// newline-delimited replies on stdout. Field names and shapes follow lib/performance/parallel (ProgramJob,
// ProgramOutcome, ProgramReply), so Node merges a Go outcome with the code that merges a worker thread's.
//
// The engine leaves to Node everything that depends on Node's own path and collation functions: Node makes file names
// relative to the working directory, stamps the pillar, sorts with compareFindings and canonicalises scanned names
// (lib/performance/engine/go-engine.ts finishOutcome).
package protocol

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// Version changes whenever a request or reply changes shape. Node refuses a binary that speaks another version.
//
// Version 2: a file that does not parse travels as a SkippedFile with Unparsed set, and Node decides how it is listed
// and noted (Flow-typed files, test locations).
//
// Version 3: a generic scan envelope (Request.Scans, answered by "scan" replies), notes that carry a dedupe key
// (Reply.Notes in place of Reply.Stderr), the package root and the parsed documents Node hands over.
//
// Version 4: Request.SkipRules, the rules a request leaves unrun.
const Version = 4

// NotesVersion is the first version whose replies carry Notes. Older requests get every note as a plain stderr line.
const NotesVersion = 3

// ScansVersion is the first version whose requests can name scans.
const ScansVersion = 3

// OldestVersion is the oldest request version the engine still answers, in that version's reply shape, so a CLI
// built before a protocol change keeps working with a newer binary while both are being developed.
const OldestVersion = 1

// Request is one round of a scan: the programs the Node planner wants scanned now.
type Request struct {
	Version int `json:"version"`
	// CurrentDirectory is process.cwd() of the CLI.
	CurrentDirectory string `json:"currentDirectory"`
	// Pillars are the analyzers to run, in order: performance, reliability, security, accessibility.
	Pillars []string `json:"pillars"`
	Policy  *Policy  `json:"policy,omitempty"`
	// ReviewFixes is reviewFixesRequested().
	ReviewFixes bool `json:"reviewFixes"`
	// SeparatesAnalyzerSkips sends analyzer failures to analyzerSkips instead of skippedFiles.
	SeparatesAnalyzerSkips bool `json:"separatesAnalyzerSkips"`
	// Snapshot is the database schema snapshot, opaque until the rules that read it are ported.
	Snapshot json.RawMessage `json:"snapshot,omitempty"`
	// SQLParser says whether the PostgreSQL parser is loaded on the Node side.
	SQLParser bool `json:"sqlParser"`
	// Only limits the run to some porting units or rule ids; the parity harness uses it. Empty means everything.
	Only *Only `json:"only,omitempty"`
	// SkipRules are rules whose findings the CLI would only count as hidden, so the engine need not run them: their
	// findings are dropped and the entries that can report nothing else do not run. Node decides which rules may be
	// skipped (lib/shared/review-first-rules.ts); empty runs every rule. Version 4.
	SkipRules []string `json:"skipRules,omitempty"`
	// Concurrency is how many programs load and scan at once; 0 lets the engine choose.
	Concurrency int `json:"concurrency,omitempty"`
	// OmitInputs skips the per-job input digests used for replaying individual outcomes.
	OmitInputs bool `json:"omitInputs,omitempty"`
	// WatchInputs lists observed paths once for the entire request, independently of OmitInputs.
	WatchInputs bool  `json:"watchInputs,omitempty"`
	Jobs        []Job `json:"jobs"`
	// Standalone lists source files no program holds, by absolute name, for the reliability entries that read syntax
	// only (lib/reliability/standalone-sources.ts). The engine answers them in one standalone reply.
	Standalone []string `json:"standalone,omitempty"`
	// ReadStandaloneSources asks the engine to read every standalone file as checkStandaloneFile does, shortening an
	// oversized one and decoding invalid UTF-8, and to answer a failed read with Skipped instead of deferring the file.
	ReadStandaloneSources bool `json:"readStandaloneSources,omitempty"`
	// Scans are the scans of the request that are not program jobs: one entry per scan kind the engine has a handler
	// for (maint, files, markup), each answered by one "scan" reply, in order, after the jobs. Version 3.
	Scans []ScanRequest `json:"scans,omitempty"`
	// PackageRoot is the folder of the loadwise package that runs the CLI: the Go engine has no import.meta.dirname,
	// and its own binary may sit inside an @loadwise/engine-* package. Version 3.
	PackageRoot string `json:"packageRoot,omitempty"`
	// Documents are the parsed documents Node hands over for files the engine does not parse itself (Astro). Version 3.
	Documents []ParsedDocument `json:"documents,omitempty"`
}

// ScanRequest is one scan of a kind: Kind picks the engine's handler, Payload is that handler's own request.
type ScanRequest struct {
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// ParsedDocument is a file that Node parsed with a parser the engine does not have. A null Document says the parser
// threw on the file, which a rule reads differently from a file that was never sent.
type ParsedDocument struct {
	// Kind names the parser: "astro" is the output of @astrojs/compiler/sync, {ast, diagnostics}.
	Kind     string          `json:"kind"`
	File     string          `json:"file"`
	Document json.RawMessage `json:"document"`
}

// Policy is PortablePolicy of lib/performance/parallel/worker-policy.ts.
type Policy struct {
	Data      map[string]json.RawMessage `json:"data"`
	Functions []string                   `json:"functions"`
	Recipe    json.RawMessage            `json:"recipe,omitempty"`
	// RuleSettings are the rule levels and options the policy's functions answer from: what a worker thread loads
	// again from the recipe. Absent from a CLI that does not send them, for which every rule is enabled.
	RuleSettings *RuleSettings `json:"ruleSettings,omitempty"`
}

// RuleSettings are the layers of createSettings (lib/shared/config.ts): the loaded loadwise.config.json and the
// configs it extends, outermost first.
type RuleSettings struct {
	// Directory is the folder of the loaded config, which option overrides resolve files against; empty without one.
	Directory string      `json:"directory,omitempty"`
	Layers    []RuleLayer `json:"layers"`
}

// RuleLayer is one config of the chain. A rule's setting is a level, or an object with a level and options.
type RuleLayer struct {
	Directory string                     `json:"directory"`
	Rules     map[string]json.RawMessage `json:"rules,omitempty"`
	Overrides []RuleOverride             `json:"overrides,omitempty"`
}

// RuleOverride is ConfigOverride: rule settings for the files its globs match, relative to the layer's folder.
type RuleOverride struct {
	Files []string                   `json:"files"`
	Rules map[string]json.RawMessage `json:"rules"`
}

type Only struct {
	Units []string `json:"units,omitempty"`
	Rules []string `json:"rules,omitempty"`
}

// Job is ProgramJob of lib/performance/parallel/program-job.ts, plus the config file its settings came from.
type Job struct {
	Index int `json:"index"`
	// Config is the tsconfig or jsconfig the planner read the settings from; empty for the config-less sweep. The
	// engine parses it natively and then applies the planner's roots.
	Config string   `json:"config,omitempty"`
	Roots  []string `json:"roots"`
	Inputs []string `json:"inputs"`
	// Settings are the compiler options as the planner built them for TypeScript 6. The engine reads only the values
	// the planner changes after parsing the config; see engine.applyPlannedSettings.
	Settings                  map[string]json.RawMessage `json:"settings"`
	WorkspacePackages         [][2]string                `json:"workspacePackages,omitempty"`
	VirtualScripts            [][2]string                `json:"virtualScripts,omitempty"`
	SharesLibs                bool                       `json:"sharesLibs"`
	RecordsSchemaToolingFiles bool                       `json:"recordsSchemaToolingFiles"`
	EnablesSchemaTooling      bool                       `json:"enablesSchemaTooling"`
	RecordsEmails             bool                       `json:"recordsEmails"`
	SourceBytes               int                        `json:"sourceBytes"`
}

// Note is one line of stderr. A note with a Key is printed once per key in the whole run, whichever job or scan
// produced it (noteOnce of lib/shared/reporting/coverage-notes.ts); one without is printed as it is. It travels as
// [key, line], with an empty key for a plain line.
type Note struct {
	Key  string
	Line string
}

func (n Note) MarshalJSON() ([]byte, error) {
	return json.Marshal([2]string{n.Key, n.Line})
}

func (n *Note) UnmarshalJSON(data []byte) error {
	var pair [2]string
	if err := json.Unmarshal(data, &pair); err != nil {
		return err
	}
	n.Key, n.Line = pair[0], pair[1]
	return nil
}

// Reply is one line of the engine's output. Kind is "hello", "outcome", "error", "standalone", "scan" or "done".
type Reply struct {
	Kind string `json:"kind"`

	// hello
	Version    int                 `json:"version,omitempty"`
	TypeScript string              `json:"typescript,omitempty"`
	Rules      []string            `json:"rules,omitempty"`
	Units      map[string][]string `json:"units,omitempty"`
	// ScanKinds are the scan kinds the binary has a handler for (version 3).
	ScanKinds []string `json:"scanKinds,omitempty"`

	// outcome
	Outcome *Outcome `json:"outcome,omitempty"`
	// Plans pairs a finding's position in the outcome's flattened findings with its fix plans.
	Plans  []Plan  `json:"plans,omitempty"`
	Inputs *Inputs `json:"inputs,omitempty"`

	// outcome and error: lines for stderr, which Node prints once each in job order. From version 3 only an error
	// carries them: a panic's stack, which has no key.
	Stderr []string `json:"stderr,omitempty"`
	// Notes are the stderr lines of an outcome or a scan with their dedupe keys (version 3).
	Notes []Note `json:"notes,omitempty"`

	// error
	Index   *int   `json:"index,omitempty"`
	Message string `json:"message,omitempty"`
	// InvalidConfig says that the project's own compiler options stopped the program, not a fault of the engine.
	InvalidConfig bool `json:"invalidConfig,omitempty"`

	// outcome and done
	Timings *Timings `json:"timings,omitempty"`

	// done: present only when the caller asked to watch the inputs of the whole request.
	ObservedInputs *ObservedInputs `json:"observedInputs,omitempty"`

	// standalone: one entry per file of the request, in its order.
	Standalone []StandaloneFile `json:"standalone,omitempty"`

	// scan: Scan is the kind of the ScanRequest answered and Result is its handler's reply, an opaque value to this
	// package. A failed scan is an "error" reply with Scan set.
	Scan   string          `json:"scan,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// StandaloneFile is what checkStandaloneFile of lib/reliability/standalone-sources.ts found in one file.
type StandaloneFile struct {
	File string `json:"file"`
	// Deferred says the engine did not check the file: it is not a plain readable source within the size limit. Node
	// checks it, which reports a failure to read in its own words.
	Deferred bool `json:"deferred,omitempty"`
	// Skipped is why the file could not be read, with ReadStandaloneSources.
	Skipped string `json:"skipped,omitempty"`
	// Findings carry the absolute file name, as checkStandaloneFile returns them. Plans pairs a finding's position
	// among them with its fix plans.
	Findings []*rule.Finding `json:"findings,omitempty"`
	Plans    []Plan          `json:"plans,omitempty"`
	// Unparsed is set for a file that does not parse and that a standalone entry would have checked.
	Unparsed *Unparsed `json:"unparsed,omitempty"`
	Stderr   []string  `json:"stderr,omitempty"`
	// Error is set when the check failed, which stops the scan as a rule that throws does in the TypeScript engine.
	Error string `json:"error,omitempty"`
}

// Outcome is ProgramOutcome before Node finishes it.
type Outcome struct {
	Index int `json:"index"`
	// Groups hold the findings in the order the analyzers produced them: file after file in input order, and for each
	// file analyzer after analyzer.
	Groups []FindingGroup `json:"groups"`
	// Scanned lists the analysed source files by compiler file name; Node canonicalises them.
	Scanned            []string                 `json:"scanned"`
	UnresolvedPackages []string                 `json:"unresolvedPackages"`
	SkippedFiles       []SkippedFile            `json:"skippedFiles"`
	FlowSkips          int                      `json:"flowSkips"`
	AnalyzerSkips      map[string][]SkippedFile `json:"analyzerSkips"`
	SchemaUses         []json.RawMessage        `json:"schemaUses"`
	EmailRoutes        []json.RawMessage        `json:"emailRoutes"`
	ToolingFunctions   []json.RawMessage        `json:"toolingFunctions"`
	TaintTotals        json.RawMessage          `json:"taintTotals,omitempty"`
	ModelUsage         []json.RawMessage        `json:"modelUsage"`
}

// FindingGroup is what one analyzer reported for one source file.
type FindingGroup struct {
	// File is the source file's compiler file name.
	File     string          `json:"file"`
	Analyzer string          `json:"analyzer"`
	Findings []*rule.Finding `json:"findings"`
}

type SkippedFile struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
	// Unparsed is set for a file that does not parse (protocol 2). Node passes it to recordUnparsedFile of
	// lib/shared/reporting/flow-skips.ts, which lists the file, counts it as Flow-typed or only notes it.
	Unparsed *Unparsed `json:"unparsed,omitempty"`
}

// Unparsed holds the syntax failures of a file that does not parse.
type Unparsed struct {
	// Failures are the diagnostics as flow-skips.ts classifies them.
	Failures []SyntaxFailure `json:"failures"`
	// Reasons are the reported reason of each failure, in the same order; Reason of the SkippedFile is the first.
	Reasons []string `json:"reasons"`
	// NoteAt is how many stderr lines of the reply precede the notes Node prints for this file.
	NoteAt int `json:"noteAt"`
}

// SyntaxFailure is SyntaxFailure of lib/shared/reporting/flow-skips.ts; Line is zero-based.
type SyntaxFailure struct {
	Code int `json:"code"`
	Line int `json:"line"`
}

type Plan struct {
	Finding int          `json:"finding"`
	Plans   *rule.Object `json:"plans"`
}

// ObservedInputs names paths to watch, including missing paths and both ends of a resolved link.
type ObservedInputs struct {
	// Files include file existence checks, even for missing files with nonstandard extensions.
	Files    []string `json:"files"`
	Listings []string `json:"listings"`
	// Probes are directory checks and realpaths not already covered by Files or Listings.
	Probes []string `json:"probes"`
}

// Inputs is everything on disk the job's outcome depended on, so a cache can replay the outcome while none of it
// changed. Digests use the formulas of lib/shared/analysis/scan-cache-job-inputs.ts, so Node validates them alone.
type Inputs struct {
	// Files are the paths the job read or probed: [path, digest]. The digest is the SHA-256 of the file's bytes in hex
	// when the job read the file, and "" when it only asked whether the path exists (Node stamps those itself; a
	// missing path is recorded too, since creating it changes the outcome).
	Files [][2]string `json:"files"`
	// Listings are the folders whose entries the job enumerated: [folder, digest], the digest over the sorted
	// "name\0type" lines joined by "\n" (type d, f, l or o), or "missing".
	Listings [][2]string `json:"listings"`
	// Realpaths are the paths the job resolved through links: [path, resolved], or "missing".
	Realpaths [][2]string `json:"realpaths"`
}

type Timings struct {
	ConfigMs  float64 `json:"configMs,omitempty"`
	BuildMs   float64 `json:"buildMs,omitempty"`
	BindMs    float64 `json:"bindMs,omitempty"`
	RulesMs   float64 `json:"rulesMs,omitempty"`
	WallMs    float64 `json:"wallMs,omitempty"`
	Parses    int64   `json:"parses,omitempty"`
	FileLoads int64   `json:"fileLoads,omitempty"`
	PeakRssMb float64 `json:"peakRssMb,omitempty"`
}
