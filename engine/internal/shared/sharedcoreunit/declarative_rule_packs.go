// Port of lib/shared/declarative-rule-packs.ts.
package sharedcoreunit

import (
	"errors"
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/orm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// DeclarativeImportRule is hoisted into model (needed by R-maint-analysis).
type DeclarativeImportRule = model.DeclarativeImportRule

var packedFilename = jsre.MustCompile(`\.loadwise-rules\.json$`, "")
var slug = jsre.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`, "")
var lineBreak = jsre.MustCompile(`[\r\n]`, "")

const maxPackBytes = 1024 * 1024

// The TS opens packs with O_NOFOLLOW and compares device and inode between lstat and fstat. The virtual file system
// has neither, so the path is resolved with realpath first and read once.
// TODO(F-scan-program): the editor's swap-while-opening guard (checkOpenedPack) has no counterpart here.

func packCandidate(directory string, requested string) (string, error) {
	candidate := nodeResolve(directory, requested)
	if nodeIsAbsolute(requested) || !system.IsPathInside(directory, candidate) {
		return "", errors.New("Rule pack paths must be relative and stay within the config directory: " + requested)
	}
	if !packedFilename.Test(requested) {
		return "", errors.New("Expected a .loadwise-rules.json file: " + requested)
	}
	return candidate, nil
}

func checkPackLocation(directory string, filename string, requested string) error {
	if !system.IsPathInside(directory, filename) {
		return errors.New("Rule pack paths must stay within the config directory: " + requested)
	}
	return nil
}

func invalidPackFile(requested string) error {
	return errors.New("Rule pack must be a regular JSON file of at most 1 MiB: " + requested)
}

func checkPackFile(fileSystem vfs.FS, filename string, requested string) error {
	info := fileSystem.Stat(filename)
	if info == nil {
		return errors.New("Cannot find rule pack " + filename)
	}
	if !info.Mode().IsRegular() || info.Size() > maxPackBytes {
		return invalidPackFile(requested)
	}
	return nil
}

func resolvePack(fileSystem vfs.FS, directory string, requested string) (string, error) {
	candidate, err := packCandidate(directory, requested)
	if err != nil {
		return "", err
	}
	if fileSystem.Stat(candidate) == nil {
		return "", errors.New("Cannot find rule pack " + candidate)
	}
	real := fileSystem.Realpath(candidate)
	if err := checkPackLocation(fileSystem.Realpath(directory), real, requested); err != nil {
		return "", err
	}
	return real, nil
}

// packSource: `buffer.toString('utf8', 0, used)` turns malformed bytes into U+FFFD.
func packSource(contents string, requested string) (string, error) {
	if len(contents) > maxPackBytes {
		return "", invalidPackFile(requested)
	}
	return decodeUTF8Lossy(contents), nil
}

func readPack(fileSystem vfs.FS, filename string, requested string) (string, error) {
	if err := checkPackFile(fileSystem, filename, requested); err != nil {
		return "", err
	}
	contents, found := fileSystem.ReadFile(filename)
	if !found {
		return "", errors.New("Cannot find rule pack " + filename)
	}
	return packSource(contents, requested)
}

func parsePack(source string, filename string) (any, error) {
	json := strings.TrimPrefix(source, "\uFEFF")
	result, err := parseOrderedJSON(json)
	if err == nil {
		err = orm.RejectDuplicateKeys(json, "rule pack key")
	}
	if err != nil {
		return nil, wrapError("Invalid JSON rule pack "+filename, err)
	}
	return result, nil
}

// wrapError is `new Error(message, { cause })`: Go's wrapping shows the message of the TS error alone, which is all a
// caller of the TS reads, and keeps the cause for errors.Unwrap.
func wrapError(message string, cause error) error {
	return &causedError{message: message, cause: cause}
}

type causedError struct {
	message string
	cause   error
}

func (thrown *causedError) Error() string {
	return thrown.message
}

func (thrown *causedError) Unwrap() error {
	return thrown.cause
}

func validSlug(value any) bool {
	text, isString := value.(string)
	return isString && jskit.Length(text) <= 64 && slug.Test(text)
}

func cleanText(value any) bool {
	text, isString := value.(string)
	return isString && jskit.Length(text) <= 500 && jskit.Length(jskit.Trim(text)) > 0 && !lineBreak.Test(text)
}

func validateImportRule(value any, namespace string, label string) (DeclarativeImportRule, error) {
	if !isRecord(value) || !validSlug(property(asRecord(value), "id")) {
		return DeclarativeImportRule{}, errors.New(label + " needs a lower-case hyphenated rule ID.")
	}
	object := asRecord(value)
	if property(object, "kind") != "forbid-static-import" {
		return DeclarativeImportRule{}, errors.New(label + " has an unsupported rule kind.")
	}
	for _, key := range ownKeys(object) {
		if !containsString([]string{"id", "kind", "module", "message", "level"}, key) {
			return DeclarativeImportRule{}, errors.New(label + " contains unsupported rule fields.")
		}
	}
	module := property(object, "module")
	if !cleanText(module) || module != jskit.Trim(module.(string)) || !cleanText(property(object, "message")) {
		return DeclarativeImportRule{}, errors.New(label + " needs a literal module specifier and a single-line message.")
	}
	level := property(object, "level")
	if level == nil {
		level = "warn"
	}
	if level != "warn" && level != "error" {
		return DeclarativeImportRule{}, errors.New(label + " level must be \"warn\" or \"error\".")
	}
	return DeclarativeImportRule{
		RuleID:  "project-" + namespace + "--" + property(object, "id").(string),
		Module:  module.(string),
		Message: property(object, "message").(string),
		Level:   level.(string),
	}, nil
}

func addPackRules(source string, filename string, rules *jskit.Map[string, DeclarativeImportRule], builtInIds *jskit.Set[string]) error {
	pack, err := parsePack(source, filename)
	if err != nil {
		return err
	}
	needsPack := errors.New(filename + " needs a version 1 rule pack with a namespace and at least one rule.")
	if !isRecord(pack) {
		return needsPack
	}
	packObject := asRecord(pack)
	packRules, rulesIsArray := property(packObject, "rules").([]any)
	if property(packObject, "version") != float64(1) || !validSlug(property(packObject, "namespace")) || !rulesIsArray || len(packRules) == 0 {
		return needsPack
	}
	for _, key := range ownKeys(packObject) {
		if !containsString([]string{"version", "namespace", "rules"}, key) {
			return needsPack
		}
	}
	namespace := property(packObject, "namespace").(string)
	for index, value := range packRules {
		importRule, err := validateImportRule(value, namespace, filename+" rules["+itoa(index)+"]")
		if err != nil {
			return err
		}
		if builtInIds.Has(importRule.RuleID) || rules.Has(importRule.RuleID) {
			return errors.New(filename + ": duplicate rule ID " + importRule.RuleID)
		}
		rules.Set(importRule.RuleID, importRule)
	}
	return nil
}

func loadRulePacks(fileSystem vfs.FS, directory string, paths []string, builtInIds *jskit.Set[string]) ([]DeclarativeImportRule, error) {
	rules := jskit.NewMap[string, DeclarativeImportRule]()
	for _, requested := range paths {
		filename, err := resolvePack(fileSystem, directory, requested)
		if err != nil {
			return nil, err
		}
		source, err := readPack(fileSystem, filename, requested)
		if err != nil {
			return nil, err
		}
		if err := addPackRules(source, filename, rules, builtInIds); err != nil {
			return nil, err
		}
	}
	return rules.Values(), nil
}
