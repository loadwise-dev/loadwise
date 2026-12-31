package plan

import (
	"path/filepath"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

// lister answers the listings of discovery with listFiles, sharing one working tree and one repository listing
// across the folders of a workspace, as the check's probe snapshot and workspaceGitEntries do.
type lister struct {
	cwd     string
	tree    *files.WorkingTree
	source  files.GitSource
	mu      sync.Mutex
	elapsed time.Duration
}

// prepare makes the repository's listing ahead of the ones that need it. A panic is dropped: it would end the process
// here, and the listing raises it again for whoever asks.
func (l *lister) prepare(directory string) {
	defer func() { _ = recover() }()
	l.source.GitEntries(directory)
}

func (l *lister) List(request workspace.ListRequest) (workspace.Listing, error) {
	started := time.Now()
	defer func() {
		l.mu.Lock()
		l.elapsed += time.Since(started)
		l.mu.Unlock()
	}()
	var coverage *files.Coverage
	if request.CollectSkipped {
		coverage = &files.Coverage{}
	}
	listed, err := files.List(request.Dir, files.Options{
		Exclude:   request.Exclude,
		IsIgnored: request.IsIgnored,
		Coverage:  coverage,
		Git:       l.source,
		Shared:    l.tree,
	})
	if err != nil {
		return workspace.Listing{}, err
	}
	listing := workspace.Listing{Files: listed}
	if coverage != nil {
		listing.Notes = coverage.Notes(l.cwd)
		for _, skipped := range coverage.SkippedFiles {
			listing.SkippedFiles = append(listing.SkippedFiles, workspace.SkippedFile{File: skipped.File, Reason: skipped.Reason})
		}
	}
	return listing, nil
}

// ProbeNotes are the lines someProjectFile prints on its way to the first match.
func (l *lister) ProbeNotes(request workspace.ListRequest, matches func(file string) bool) []string {
	coverage := &files.Coverage{}
	// A probe that fails is one the listing before it reports.
	_, _ = files.SomeFile(request.Dir, matches, request.IsIgnored, coverage, l.tree)
	return coverage.Notes(l.cwd)
}

// discoveryOptions are the check selections workspace.Discover plans the children for.
func discoveryOptions(check *lwconfig.CheckOptions, lister workspace.Lister, getenv func(string) string) workspace.Options {
	values := check.Values
	flags := workspace.CheckFlags{
		LoadwiseConfig:    check.Settings.Filename,
		Text:              check.Format == "text",
		IncludeContextual: values.IncludeContextual,
		Staged:            values.Staged,
		ChangedSince:      values.ChangedSince,
		Online:            values.Online,
		SkipHiddenRules:   lwconfig.SkipsHiddenRules(check, getenv),
		Ignored:           values.Ignore,
		Ignore:            map[string][]string{},
	}
	if values.FailOn != nil {
		flags.FailOn = *values.FailOn
	}
	if values.MinImpact != nil {
		flags.MinImpact = *values.MinImpact
	}
	if baseline := check.Baseline.Baseline; baseline != nil {
		if baseline.File == nil {
			flags.Baseline = filepath.Join(check.Directory, "loadwise-baseline.json")
		} else {
			flags.Baseline = resolvePath(check.Cwd, *baseline.File)
		}
	}
	for _, checker := range []string{"perf", "rel", "maint", "sec", "a11y"} {
		flags.Ignore[checker] = lwconfig.IgnoredRules(check, checker)
	}
	options := workspace.Options{
		Project:    check.Directory,
		Workspaces: values.Workspace,
		Checkers:   check.Selected,
		Flags:      flags,
		Lister:     lister,
	}
	if settings := check.Settings; settings.HasIgnore() {
		cwd := check.Cwd
		options.IsScanned = func(absolute string) bool { return !settings.IsIgnored(cwd, absolute, false) }
	}
	return options
}
