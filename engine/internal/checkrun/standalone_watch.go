package checkrun

// One refresh of `loadwise perf|rel|a11y --watch`: the watching process starts it with LOADWISE_INTERNAL_WATCH_SCAN=1,
// drops --watch from the command line and writes on standard input what only it remembers.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/plan"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/tsconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const watchScanVariable = "LOADWISE_INTERNAL_WATCH_SCAN"

// A file that does not parse is skipped with the compiler's diagnostic, which ends in its code. A half-written project
// config is skipped too.
var syntaxFailure = regexp.MustCompile(`\(TS\d+\)$|^Invalid compiler configuration `)

// watchScan is WatchScan of watch-rescan.ts.
type watchScan struct {
	// Config is the project config found at start, so deleting it is an error instead of a switch to another one.
	Config string `json:"config"`
	// RequiredSettings is the Loadwise config that must exist, when the watch started from it.
	RequiredSettings *string `json:"requiredSettings"`
	// KeepsPreviousSettings is false when the settings also hold the query policy.
	KeepsPreviousSettings bool                     `json:"keepsPreviousSettings"`
	PreviousSettings      *lwconfig.PreviousConfig `json:"previousSettings"`
}

func readWatchScan(input io.Reader) (*watchScan, error) {
	scan := &watchScan{}
	if err := json.NewDecoder(input).Decode(scan); err != nil {
		return nil, fmt.Errorf("The watch context cannot be read: %w", err)
	}
	return scan, nil
}

// sourceSettings are loadSourceSettings, or watchScanSettings for a refresh, where invalid new settings keep the
// previous ones.
func (s *standaloneRun) sourceSettings(directory string) (*lwconfig.Settings, error) {
	ignore := s.args.Multiples["ignore"]
	if s.watch == nil {
		return lwconfig.LoadSourceSettings(directory, s.args.value("loadwise-config"), ignore, s.getenv)
	}
	settings, err := lwconfig.LoadSourceSettings(directory, s.watch.RequiredSettings, ignore, s.getenv)
	var failure *lwconfig.Error
	if err == nil || !s.watch.KeepsPreviousSettings || !errors.As(err, &failure) {
		return settings, err
	}
	s.note("Keeping previous watch settings: " + system.TerminalSafe(failure.Message))
	return lwconfig.SettingsFromPrevious(s.watch.PreviousSettings, ignore, s.getenv)
}

// requireWatchedConfig is requireWatchedConfig of watch-rescan.ts.
func (s *standaloneRun) requireWatchedConfig() error {
	if _, found := s.context.Session.FS().ReadFile(s.watch.Config); !found {
		return lwconfig.NewError("Project config does not exist: " + s.watch.Config)
	}
	parsed, err := tsconfig.Parse(s.watch.Config, tsconfig.OSHost(s.options.Cwd))
	// The scan reports what is wrong with a config that does not parse.
	if err == nil && len(parsed.ProjectReferences) > 0 {
		return lwconfig.NewError("Watch a leaf project with -p. This config contains project references.")
	}
	return nil
}

// requireParsedSources fails the whole refresh for a half-written file, so its findings do not look fixed while it
// is being typed.
func (s *standaloneRun) requireParsedSources(scan *plan.SourceScan) error {
	skipped := slices.Clone(scan.SkippedFiles)
	for _, analyzer := range scan.AnalyzerSkips {
		skipped = append(skipped, analyzer...)
	}
	var reasons []string
	for _, file := range skipped {
		if syntaxFailure.MatchString(file.Reason) && !slices.Contains(reasons, file.Reason) {
			reasons = append(reasons, file.Reason)
		}
	}
	if len(reasons) == 0 {
		return nil
	}
	return &watchFailure{message: strings.Join(reasons, "\n")}
}

// watchFailure ends one refresh: the watch goes on, so only its message is printed.
type watchFailure struct{ message string }

func (failure *watchFailure) Error() string { return failure.message }
