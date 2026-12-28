package engine

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendfrontend"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coveragenotes/flowskips"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/markupscan"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	markupA11y   = "a11y"
	markupPerf   = "perf"
	markupEditor = "editor"
)

func init() {
	RegisterScanKind(ScanKind{Name: "markup", Handler: runMarkup})
	rule.RegisterDirect(
		rule.Direct{Checker: markupA11y, Entry: "analyzeTemplateFile", Unit: "H-a11y-template", Run: replayMarkup},
		rule.Direct{Checker: markupPerf, Entry: "scanPerfMarkup", Unit: "H-perf-markup", Run: replayMarkup},
		rule.Direct{Checker: markupPerf, Entry: "scanVueTracking", Unit: "H-perf-markup", Run: replayMarkup},
	)
}

func replayMarkup(call *rule.DirectCall) ([]*rule.Finding, error) {
	source, ok := call.Files[call.Target]
	if !ok {
		return nil, rule.Unsupported("missing markup file %s", call.Target)
	}
	// The fixture runner mounts standalone inputs under its synthetic root, outside the
	// exporter checkout. Angular must resolve relative sibling scripts in that same tree.
	file := strings.TrimPrefix(call.Target, fixtureStandaloneRoot+"/")
	if file != call.Target {
		call.Scan.CurrentDirectory = fixtureStandaloneRoot
	}
	if call.ReportedAs != "" {
		file = call.ReportedAs
	}
	var findings []*rule.Finding
	switch call.Entry {
	case "scanVueTracking":
		findings, _ = frontendfrontend.ScanVueTracking(call.Target, source)
	case "scanPerfMarkup":
		findings, _ = markupscan.ScanPerfMarkup(call.Target, source)
	default:
		if document, ok := call.Arguments["astroDocument"]; ok {
			scanservice.Of(call.Scan).AddDocument("astro", file, document)
		}
		findings, _ = coreautofocustemplate.AnalyzeTemplateFile(call.Scan.FS, file, source, nil)
	}
	for _, finding := range findings {
		rebaseMarkupFinding(finding, file)
	}
	return findings, nil
}

// Template findings may point to other elements in the same document.
func rebaseMarkupFinding(finding *rule.Finding, file string) {
	original := finding.File()
	finding.Set("file", file)
	value, _ := finding.Get("related")
	related, _ := value.([]*rule.Object)
	for _, location := range related {
		if location.String("file") == original {
			location.Set("file", file)
		}
	}
}

type markupResult struct {
	ScannedFiles int                    `json:"scannedFiles"`
	Findings     []*rule.Finding        `json:"findings"`
	SkippedFiles []protocol.SkippedFile `json:"skippedFiles,omitempty"`
}

type markupInput struct {
	Mode         string            `json:"mode"`
	Files        []string          `json:"files"`
	AstroSources map[string]string `json:"astroSources"`
	AstroErrors  map[string]string `json:"astroErrors"`
}

func (input markupInput) source(run *KindRun, file string) (string, error) {
	// Like Node's reader, quote the native path if realpath cannot resolve the file.
	nativeFile := filepath.FromSlash(file)
	switch strings.ToLower(path.Ext(file)) {
	case ".astro":
		if reason, ok := input.AstroErrors[file]; ok {
			return "", fmt.Errorf("%s", reason)
		}
		return input.AstroSources[file], nil
	case ".svelte":
		return system.ReadComponentSource(run.FS, nativeFile, "Svelte")
	case ".vue":
		return system.ReadComponentSource(run.FS, nativeFile, "Vue")
	}
	if template.JinjaHtmlFile.Test(file) {
		return system.ReadComponentSource(run.FS, nativeFile, "Jinja")
	}
	return system.ReadHTMLSource(run.FS, nativeFile)
}

func (input markupInput) analyze(run *KindRun, file string) (findings []*rule.Finding, skip string, err error) {
	source, err := input.source(run, file)
	if err != nil {
		return nil, "", err
	}
	defer func() {
		switch failure := recover().(type) {
		case nil:
		case *template.TemplateNestingLimitError, *template.TemplateBraceBudgetError, *coreautofocustemplate.UnsupportedVuePreprocessorError, *coreautofocustemplate.UnterminatedVueComponentError:
			err = fmt.Errorf("%v", failure)
		default:
			panic(failure)
		}
	}()
	var document *template.MarkupDocument
	if input.Mode == markupPerf || input.Mode == markupEditor && markupscan.IsPerfMarkupFile(file) {
		findings, document = markupscan.ScanPerfMarkup(file, source)
		if input.Mode == markupPerf || document == nil {
			return findings, "", nil
		}
	}
	accessibility, skip := coreautofocustemplate.AnalyzeTemplateFile(run.FS, file, source, document)
	return append(accessibility, findings...), skip, nil
}

// markupOutcome is what scanning one file found. The files are scanned together and reported in order.
type markupOutcome struct {
	findings []*rule.Finding
	skip     string
	err      error
	notes    []rule.Note
	// fatal ends the scan with an error, panicked with the panic of a defect.
	fatal    error
	panicked any
}

// scanFile analyzes one file, keeping its notes apart from those of the files scanned beside it.
func (input markupInput) scanFile(run *KindRun, file string) (outcome markupOutcome) {
	files, onKindFS := run.FS.(*kindFS)
	if strings.EqualFold(path.Ext(file), ".astro") {
		// Node supplied the source and parse tree, so this path never reaches the disk reader.
		if onKindFS {
			files.watch.file(file)
		}
		_, failed := input.AstroErrors[file]
		_, sent := input.AstroSources[file]
		_, parsed := scanservice.ParsedDocument(run.Scan, "astro", file)
		if !failed && (!sent || !parsed) {
			outcome.fatal = fmt.Errorf("missing Astro input for %s", file)
			return outcome
		}
	}
	fileRun := *run
	if onKindFS {
		fileRun.Program = &rule.Program{Scan: run.Scan, FS: files.scanFS}
		fileRun.FS = &kindFS{scanFS: files.scanFS, program: fileRun.Program}
		defer func() { outcome.notes = fileRun.Program.TakeKeyedNotes() }()
	}
	defer func() { outcome.panicked = recover() }()
	outcome.findings, outcome.skip, outcome.err = input.analyze(&fileRun, file)
	return outcome
}

func runMarkup(run *KindRun, payload json.RawMessage) (any, error) {
	var input markupInput
	if err := json.Unmarshal(payload, &input); err != nil {
		return nil, err
	}
	checker := map[string]string{markupPerf: "performance", markupA11y: "accessibility", markupEditor: "accessibility and performance"}[input.Mode]
	if checker == "" {
		return nil, fmt.Errorf("unknown markup mode %q", input.Mode)
	}
	result := markupResult{Findings: []*rule.Finding{}}
	skips := &coveragenotes.SkippedFiles{}
	tests := &flowskips.Environment{FS: run.FS, CurrentDirectory: run.Scan.CurrentDirectory}
	outcomes := make([]markupOutcome, len(input.Files))
	parallel.For(len(input.Files), runtime.GOMAXPROCS(0), func(index int) {
		outcomes[index] = input.scanFile(run, input.Files[index])
	})
	for index, file := range input.Files {
		outcome := &outcomes[index]
		if outcome.fatal != nil {
			return nil, outcome.fatal
		}
		if outcome.panicked != nil {
			panic(outcome.panicked)
		}
		run.Program.AddNotes(outcome.notes)
		relative := system.RelativePosix(run.Scan.CurrentDirectory, file)
		findings, skip, err := outcome.findings, outcome.skip, outcome.err
		if err != nil || skip != "" {
			note := fmt.Sprintf("The %s analysis of %s was skipped (%s).", checker, relative, skip)
			if err != nil {
				skip = err.Error()
				note = fmt.Sprintf("The %s analysis of %s failed (%s). Skipped that file.", checker, relative, skip)
			}
			// Minified test and fixture pages are treated like unparsed test scripts: noted, but no gap in the coverage.
			if skip == coreautofocustemplate.MinifiedSkipReason && tests.InTestLocation(file, relative) {
				coveragenotes.NoteOnce(run.Program, "minified test markup "+relative, "Note: "+note)
				continue
			}
			coveragenotes.RecordSkippedFile(run.Program, skips, model.SkippedFile{File: relative, Reason: skip}, note)
			continue
		}
		result.ScannedFiles++
		for _, finding := range findings {
			finding.Set("file", relative)
		}
		result.Findings = append(result.Findings, findings...)
	}
	for _, skip := range skips.Entries {
		result.SkippedFiles = append(result.SkippedFiles, protocol.SkippedFile{File: skip.File, Reason: skip.Reason})
	}
	return result, nil
}
