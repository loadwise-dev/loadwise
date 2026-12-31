package lwconfig

// What a standalone checker (`loadwise perf`, `rel`, `maint`, `sec`, `a11y`) has beside the options it shares with
// `loadwise check`.

import (
	"encoding/json"
	"errors"
	"fmt"
	iofs "io/fs"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/orm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// StandaloneOptions are set on the CheckOptions of a standalone checker run.
type StandaloneOptions struct {
	// PolicyFile is the absolute --policy file (perf, rel, sec, a11y) or --config file (maint); "" without one.
	PolicyFile string
	// NamedFiles is true when source or markup files were named, so the scan is not of the whole project.
	NamedFiles bool
	// ProgramsOnly is set for a refresh of a --watch command.
	ProgramsOnly bool
	// Snapshot is the --schema snapshot as written, validated; nil without one.
	Snapshot json.RawMessage
	// Fix is set for --fix: review fixes are asked for, and a scan that leaves sources unread is refused.
	Fix bool
}

// errInvalidPolicyJSON is the SyntaxError of a strict JSON policy file.
var errInvalidPolicyJSON = errors.New("invalid JSON")

// readPolicyJSON is readPolicyJsonFile of lib/shared/system/jsonc-config.ts: the value and the comment-masked text. A
// syntax error of a .json file is errInvalidPolicyJSON.
func readPolicyJSON(filename string) (any, string, error) {
	raw, err := observed.ReadFile(filename)
	if errors.Is(err, iofs.ErrNotExist) {
		return nil, "", fmt.Errorf("ENOENT: no such file or directory, open '%s'", filename)
	}
	if err != nil {
		return nil, "", err
	}
	contents := strings.TrimPrefix(string(raw), "\uFEFF")
	jsonc := strings.ToLower(extname(filename)) == ".jsonc"
	if jsonc {
		if contents, err = template.MaskJsonComments(filename, contents); err != nil {
			return nil, "", err
		}
	}
	value, err := parseJSON(contents)
	switch {
	case errors.Is(err, jskit.ErrJSONTooDeep):
		return nil, "", jskit.ErrJSONTooDeep
	case err != nil && jsonc:
		return nil, "", template.JsoncSyntaxError(filename, contents, err.Error(), "JSONC")
	case err != nil:
		return nil, "", errInvalidPolicyJSON
	}
	return ordered(value), contents, nil
}

// LoadQueryPolicy loads the query policy of a --policy file, with the message its caller reports.
func LoadQueryPolicy(filename string) (*rule.Object, error) {
	policy, err := loadQueryPolicy(filename)
	if err != nil {
		return nil, newError("Cannot load query policy " + filename + ": " + err.Error())
	}
	return policy, nil
}

func loadQueryPolicy(filename string) (*rule.Object, error) {
	value, contents, err := readPolicyJSON(filename)
	if errors.Is(err, errInvalidPolicyJSON) {
		return nil, errors.New("Query policy file contains invalid JSON.")
	}
	if errors.Is(err, jskit.ErrJSONTooDeep) {
		return nil, fmt.Errorf("Query policy file %w.", err)
	}
	if err != nil {
		return nil, err
	}
	if err := orm.RejectDuplicateKeys(contents, "query policy key"); err != nil {
		return nil, err
	}
	return ValidateQueryPolicy(value)
}

// ReadPolicyFile reads the JSON of a --config policy or a --graph file.
func ReadPolicyFile(filename string) (any, error) {
	value, _, err := readPolicyJSON(filename)
	if errors.Is(err, errInvalidPolicyJSON) {
		return nil, newError("Invalid JSON in " + filename)
	}
	if errors.Is(err, jskit.ErrJSONTooDeep) {
		return nil, newError(filename + " " + err.Error() + ".")
	}
	if err != nil {
		return nil, newError(err.Error())
	}
	return value, nil
}

// ExtractBaselineFlags is extractBaselineFlags of lib/shared/reporting/baseline-flags.ts.
func ExtractBaselineFlags(args []string) ([]string, BaselineOptions, error) {
	return extractBaselineFlags(args)
}

// NewError is an Error a command throws, which prints the crash-report hint unless its message is a known one.
func NewError(message string) *Error { return newError(message) }

// NewUsageError is a CliUsageError.
func NewUsageError(message string) *Error { return usageError(message) }

// Preprocess is what bin/loadwise.ts does to a command line before any command reads it: it takes --concurrency
// out, renames --all-findings and drops a leading --report-crashes.
func Preprocess(argv []string, getenv func(string) string) ([]string, error) {
	args, concurrency, given := takeConcurrencyOption(argv)
	if !given {
		concurrency = getenv("LOADWISE_CONCURRENCY")
	}
	if !validConcurrency(concurrency) {
		return nil, &Error{Message: "--concurrency must be off, auto or a positive whole number (got " + concurrency + ").", Plain: true}
	}
	args = renameAllFindingsOption(args)
	if len(args) > 0 && args[0] == "--report-crashes" {
		args = args[1:]
	}
	return args, nil
}

// ObjectWithKeys checks that a value is an object with only the allowed keys.
func ObjectWithKeys(value any, allowed []string, name string) (*rule.Object, error) {
	return objectWithKeys(value, allowed, name)
}

// RelativeName validates a project-relative name that cannot be the root.
func RelativeName(value any) (string, error) { return relativeName(value, false) }
