package tsconfig

import (
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// BrokenConfig is a config whose content is lost to a check, in part or whole: it has a JSON syntax error, cannot be
// read, or names a config that is missing or circular.
type BrokenConfig struct {
	File    string
	Message string
}

// Reason is what a report and its note say about the config.
func (broken BrokenConfig) Reason() string {
	return "Invalid compiler configuration " + broken.File + ": " + broken.Message
}

// UnreadableConfig is the BrokenConfig of a config that exists but cannot be read.
func UnreadableConfig(path string) BrokenConfig {
	config, _ := unreadableDiagnostic(filepath.FromSlash(path)).lostContent()
	return config
}

// Unreadable reports that the config itself cannot be read.
func (parsed *Parsed) Unreadable() bool {
	return parsed.ownError != nil && parsed.ownError.unreadable != ""
}

// SyntaxError is TypeScript's first parse error of config text, "" when it parses. Comments and trailing commas are
// allowed.
func SyntaxError(fileName, text string) string {
	if diagnostics := parseJSONText(fileName, text).diagnostics; len(diagnostics) > 0 {
		return diagnostics[0].Text
	}
	return ""
}

func unreadableDiagnostic(path string) *Diagnostic {
	diagnostic := newCompilerDiagnostic(diagnosticCannotReadFile, path)
	diagnostic.unreadable = path
	return diagnostic
}

// lostContent reports a diagnostic that says a config's content was not read.
func (diagnostic *Diagnostic) lostContent() (BrokenConfig, bool) {
	switch {
	case diagnostic.lostBaseOf != "":
		message := diagnostic.Text
		if diagnostic.Code == diagnosticCannotReadFile.code {
			missing := quotedName.FindStringSubmatch(message)[1]
			message = formatMessage(diagnosticCannotReadFile, []string{filepath.FromSlash(missing)})
		}
		return BrokenConfig{File: filepath.FromSlash(diagnostic.lostBaseOf), Message: message}, true
	case diagnostic.unreadable != "":
		file := filepath.FromSlash(diagnostic.unreadable)
		return BrokenConfig{File: file, Message: formatMessage(diagnosticCannotReadFile, []string{file})}, true
	case diagnostic.source != nil && slices.Contains(diagnostic.source.diagnostics, diagnostic):
		return BrokenConfig{File: filepath.FromSlash(diagnostic.File), Message: diagnostic.Text}, true
	}
	return BrokenConfig{}, false
}

// BrokenConfigs are the configs of parsed, its own first and then those it extends.
func (parsed *Parsed) BrokenConfigs() []BrokenConfig {
	var broken []BrokenConfig
	seen := map[string]bool{}
	add := func(diagnostic *Diagnostic) {
		if config, lost := diagnostic.lostContent(); lost && !seen[config.File] {
			seen[config.File] = true
			broken = append(broken, config)
		}
	}
	if parsed.ownError != nil {
		add(parsed.ownError)
	}
	for _, diagnostic := range parsed.Errors {
		add(diagnostic)
	}
	return broken
}

// LostBases are the errors about a base config that yields nothing. A scan tolerates them for a config it found by
// itself, not for one the user named.
func (parsed *Parsed) LostBases() []*Diagnostic {
	return slices.DeleteFunc(slices.Clone(parsed.Errors), func(diagnostic *Diagnostic) bool { return diagnostic.lostBaseOf == "" })
}

// MissingConfig is the BrokenConfig of configFile when it names a project config that does not exist.
func MissingConfig(configFile, missing string) BrokenConfig {
	message := formatMessage(diagnosticCannotReadFile, []string{filepath.FromSlash(missing)})
	return BrokenConfig{File: filepath.FromSlash(configFile), Message: message}
}

// BlockingErrors are the diagnostics of errors that still stop a scan of parsed. A broken config's own values are
// recovered guesses, so none of its diagnostics stop one; for a broken base, neither do those that follow from the
// missing content.
func (parsed *Parsed) BlockingErrors(errors []*Diagnostic) []*Diagnostic {
	if parsed.ownError != nil {
		return nil
	}
	if len(parsed.BrokenConfigs()) == 0 {
		return errors
	}
	return slices.DeleteFunc(slices.Clone(errors), func(diagnostic *Diagnostic) bool {
		_, lost := diagnostic.lostContent()
		return lost || diagnostic.Code == diagnosticNoInputs.code || diagnostic.Code == diagnosticFilesListEmpty.code
	})
}

// DefaultFileNames are the root files configFile's folder has when the config says nothing.
func DefaultFileNames(configFile string, host Host) []string {
	currentDirectory := host.CurrentDirectory()
	parse := &parser{host: host, caseSensitive: host.UseCaseSensitiveFileNames()}
	basePath := tspath.GetNormalizedAbsolutePath(tspath.GetDirectoryPath(configFile), currentDirectory)
	configFileName := tspath.GetNormalizedAbsolutePath(configFile, currentDirectory)
	return parse.parseContent(parseJSONText(configFile, "{}"), basePath, configFileName, ComponentExtensions).FileNames
}
