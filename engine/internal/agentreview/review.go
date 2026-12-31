// Package agentreview is `loadwise agent verify`, `triage` and `verdicts` of lib/shared/agent.
package agentreview

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Commands are the `loadwise agent` subcommands this package answers.
var Commands = []string{"triage", "verdicts", "verify"}

// ReviewDirectory is the folder of a well-formed saved review event; the package that reads saved reports sets it.
var ReviewDirectory func(event jsv.Value) (string, bool)

// Failure is a command that could not run. Expected marks a mistake in what was asked, which gets no
// unexpected-error note.
type Failure struct {
	Message  string
	Expected bool
}

func (failure *Failure) Error() string { return failure.Message }

// expectedMessage is EXPECTED_CLI_ERROR_RE of lib/shared/system/sentry.ts.
var expectedMessage = regexp.MustCompile(`^(?:Usage:|Unknown (?:option|.*rule|--)|Choose (?:either |one of )|Option '[^']+' argument|Pass one checker name|Expected (?:an existing|a project directory|a project-relative path|a nonempty)|--[a-z][a-z-]* (?:must be|is only valid|cannot be combined|supports|accepts|is read-only|apply to)|Invalid |Cannot (?:combine|load) |Cannot find (?:tsconfig|jsconfig|config|project|file|directory)\b|No (?:tsconfig|inputs were found|supported source files|package-lock\.json|such project directory:)|Baseline not found:|ENOENT:|error TS\d+:|Option '[^']+' must be|Unsupported |.* must be an array\.|check never changes (?:source )?files\.|--uncommitted requires a Git repository|fix accepts at most one project directory\.|Project directory ".*" (?:does not exist|is not a directory)\.|Workspace packages are missing|Trace file contains invalid JSON|The Sublime package link at .* has a missing target.|Initialize local review history|The (?:Performance|Reliability|Maintainability|Security|Accessibility) scan did not complete|.*\.findings contains a finding|(?:--(?:staged|changed-since) could not read git changes: )?(?:Git (?:refuses to|cannot) read this repository|Git cannot find the commit or branch |the current branch has no commit yet\.))`)

// Expected reports whether a failure is a known mistake by its wording.
func Expected(err error) bool {
	var failure *Failure
	if errors.As(err, &failure) && failure.Expected {
		return true
	}
	return expectedMessage.MatchString(strings.TrimSpace(err.Error()))
}

func failf(format string, values ...any) error {
	return &Failure{Message: fmt.Sprintf(format, values...)}
}

// Run answers `loadwise agent <command> <args>` in the folder cwd, with command one of Commands, and returns the exit
// code.
func Run(cwd, command string, args []string, stdout, stderr io.Writer) (int, error) {
	switch command {
	case "verify":
		return runVerify(cwd, args, stdout, stderr)
	case "triage":
		return runTriage(cwd, args, stdout, stderr)
	}
	return runVerdicts(cwd, args, stdout)
}

// parseArgs is node:util parseArgs in strict mode; without positionals it refuses them.
func parseArgs(args []string, positionals bool, options ...lwconfig.Option) (*lwconfig.ParsedArgs, error) {
	parsed, err := lwconfig.ParseArgs(args, options)
	var failure *lwconfig.Error
	if errors.As(err, &failure) {
		message := failure.Message
		if !positionals {
			message, _, _ = strings.Cut(message, ". To specify a positional argument")
		}
		return nil, &Failure{message, failure.Usage}
	}
	if err != nil {
		return nil, err
	}
	if !positionals && len(parsed.Positionals) > 0 {
		return nil, failf("Unexpected argument '%s'. This command does not take positional arguments", parsed.Positionals[0])
	}
	return parsed, nil
}

func boolean(name, short string) lwconfig.Option {
	return lwconfig.Option{Name: name, Short: short, Type: "boolean"}
}

func stringOption(name string) lwconfig.Option { return lwconfig.Option{Name: name, Type: "string"} }

func flavor() nodepath.Flavor {
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

// resolve is path.resolve(base, file).
func resolve(base, file string) string { return flavor().Resolve(base, file) }

// relativePosix is relativePosix of lib/shared/system/posix-path.ts, with from and to absolute.
func relativePosix(from, to string) string { return flavor().RelativePosix(from, from, to) }

// utf16Text is Buffer.toString('utf16le').
func utf16Text(raw []byte) string {
	units := make([]uint16, len(raw)/2)
	for index := range units {
		units[index] = uint16(raw[2*index]) | uint16(raw[2*index+1])<<8
	}
	return string(utf16.Decode(units))
}

// readJSON reads a report or outcomes file, in UTF-8 or UTF-16 with a byte order mark.
func readJSON(cwd, file string) (jsv.Value, error) {
	path := resolve(cwd, file)
	if info, err := observed.Stat(path); err == nil && info.IsDir() {
		return nil, errors.New("EISDIR: illegal operation on a directory, read")
	}
	raw, err := observed.ReadFile(path)
	if err != nil {
		var pathError *fs.PathError
		if errors.As(err, &pathError) {
			pathError.Path, pathError.Op = filepath.Clean(path), "open"
		}
		return nil, checkrun.FileError(err)
	}
	if len(raw) >= 2 && raw[0] == 0xfe && raw[1] == 0xff && len(raw)%2 == 0 {
		for index := 0; index < len(raw); index += 2 {
			raw[index], raw[index+1] = raw[index+1], raw[index]
		}
	}
	var text string
	if len(raw) >= 2 && raw[0] == 0xff && raw[1] == 0xfe {
		text = utf16Text(raw)
	} else {
		text = system.DecodeUTF8(raw)
	}
	value, err := jsv.Parse(strings.TrimPrefix(text, "\ufeff"))
	if err != nil {
		return nil, failf("Invalid JSON in %s.", file)
	}
	return value, nil
}

var statuses = []string{"fixed", "verified", "intentional", "false-positive", "deferred"}

func isStatus(value jsv.Value) bool {
	status, ok := value.(string)
	return ok && slices.Contains(statuses, status)
}

var (
	evidenceText  = regexp.MustCompile(`[\p{L}\p{N}]`)
	emptyEvidence = regexp.MustCompile(`(?i)^(?:n/?a|none|tbd|todo|ok|done|passed|reviewed|fixed|verified|intentional|false[- ]positive|deferred)[.!]?$`)
)

// hasEvidence is the standard a saved decision has to meet, the one the verdict replay applies.
func hasEvidence(value jsv.Value) bool {
	text, ok := value.(string)
	return ok && evidenceText.MatchString(text) && !emptyEvidence.MatchString(jskit.Trim(text))
}

// jsString is String(value) of a parsed JSON value or undefined.
func jsString(value jsv.Value) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return "null"
	case *jsv.Object:
		return "[object Object]"
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			if item != nil {
				parts[index] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	}
	if jsv.IsUndefined(value) {
		return "undefined"
	}
	return jsv.MustStringify(value, 0)
}
