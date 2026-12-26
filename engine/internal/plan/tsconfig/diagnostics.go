package tsconfig

import (
	"strconv"
	"strings"
)

// Diagnostic is a TypeScript config diagnostic. File is empty and Start and Length are -1 for a diagnostic
// without a location.
type Diagnostic struct {
	Code     int
	Category int
	Text     string
	File     string
	Start    int
	Length   int

	source *sourceFile
	// unreadable is the path of a config that exists but cannot be read.
	unreadable string
	// lostBaseOf is the config naming a base that yields nothing: it is missing, or extends back into its chain.
	lostBaseOf string
	// generatedBase marks a missing base that a tool has not written yet (see IsGenerated).
	generatedBase bool
}

// LineAndCharacter returns the zero-based line and UTF-16 column of the diagnostic start, as TypeScript's
// getLineAndCharacterOfPosition does. ok is false for a diagnostic without a location.
func (diagnostic *Diagnostic) LineAndCharacter() (line, character int, ok bool) {
	if diagnostic.source == nil || diagnostic.Start < 0 {
		return 0, 0, false
	}
	line, character = diagnostic.source.lineAndCharacter(diagnostic.Start)
	return line, character, true
}

// DiagnosticText is diagnosticText in lib/performance/project-host.ts: the message, prefixed with
// `file(line,column) ` when the diagnostic has a location.
func DiagnosticText(diagnostic *Diagnostic) string {
	line, character, ok := diagnostic.LineAndCharacter()
	if !ok {
		return diagnostic.Text
	}
	return diagnostic.File + "(" + strconv.Itoa(line+1) + "," + strconv.Itoa(character+1) + ") " + diagnostic.Text
}

type message struct {
	code     int
	category int
	text     string
}

const categoryError = 1

var (
	diagnosticCircularity                  = &message{18000, categoryError, "Circularity detected while resolving configuration: {0}"}
	diagnosticExcludesDidYouMeanExclude    = &message{6114, categoryError, "Unknown option 'excludes'. Did you mean 'exclude'?"}
	diagnosticEmptyString                  = &message{18051, categoryError, "Compiler option '{0}' cannot be given an empty string."}
	diagnosticFileNotFound                 = &message{6053, categoryError, "File '{0}' not found."}
	diagnosticCannotReadFile               = &message{5083, categoryError, "Cannot read file '{0}'."}
	diagnosticFilesListEmpty               = &message{18002, categoryError, "The 'files' list in config file '{0}' is empty."}
	diagnosticNoInputs                     = &message{18003, categoryError, "No inputs were found in config file '{0}'. Specified 'include' paths were '{1}' and 'exclude' paths were '{2}'."}
	diagnosticRequiresType                 = &message{5024, categoryError, "Compiler option '{0}' requires a value of type {1}."}
	diagnosticCommandLineOnly              = &message{6266, categoryError, "Option '{0}' can only be specified on command line."}
	diagnosticArgumentMustBe               = &message{6046, categoryError, "Argument for '{0}' option must be: {1}."}
	diagnosticUnknownCompilerOption        = &message{5023, categoryError, "Unknown compiler option '{0}'."}
	diagnosticUnknownCompilerOptionDidYou  = &message{5025, categoryError, "Unknown compiler option '{0}'. Did you mean '{1}'?"}
	diagnosticUnknownValue                 = &message{6046, categoryError, "Unknown value '{0}' for compiler option '{1}'. {2}"}
	diagnosticUnknownWatchOption           = &message{5078, categoryError, "Unknown watch option '{0}'."}
	diagnosticUnknownWatchOptionDidYou     = &message{5079, categoryError, "Unknown watch option '{0}'. Did you mean '{1}'?"}
	diagnosticUnknownTypeAcquisition       = &message{17010, categoryError, "Unknown type acquisition option '{0}'."}
	diagnosticUnknownTypeAcquisitionDidYou = &message{17018, categoryError, "Unknown type acquisition option '{0}'. Did you mean '{1}'?"}
	diagnosticOnlyWithBuild                = &message{5093, categoryError, "Compiler option '--{0}' may only be used with '--build'."}
	diagnosticBuildFirst                   = &message{6369, categoryError, "Option '--build' must be the first command line argument."}
	diagnosticInsideCompilerOptions        = &message{6258, categoryError, "'{0}' should be set inside the 'compilerOptions' object of the config json file"}
	diagnosticRootMustBeObject             = &message{5092, categoryError, "The root value of a '{0}' file must be an object."}
	diagnosticPropertyAssignmentExpected   = &message{1136, categoryError, "Property assignment expected."}
	diagnosticDoubleQuotesExpected         = &message{1327, categoryError, "String literal with double quotes expected."}
	diagnosticModifierOnlyInTypeScript     = &message{8009, categoryError, "The '{0}' modifier can only be used in TypeScript files."}
	diagnosticPropertyValueKinds           = &message{1328, categoryError, "Property value can only be string literal, numeric literal, 'true', 'false', 'null', object literal or array literal."}
	diagnosticTrailingRecursion            = &message{5010, categoryError, "File specification cannot end in a recursive directory wildcard ('**'): '{0}'."}
	diagnosticParentAfterRecursion         = &message{5065, categoryError, "File specification cannot contain a parent directory ('..') that appears after a recursive directory wildcard ('**'): '{0}'."}
	diagnosticExpected                     = &message{1005, categoryError, "'{0}' expected."}
	diagnosticUnterminatedStringLiteral    = &message{1002, categoryError, "Unterminated string literal."}
	diagnosticInvalidCharacter             = &message{1127, categoryError, "Invalid character."}
	diagnosticExpressionExpected           = &message{1109, categoryError, "Expression expected."}
	diagnosticExpressionOrCommaExpected    = &message{1137, categoryError, "Expression or comma expected."}
	diagnosticAsteriskSlashExpected        = &message{1010, categoryError, "'*/' expected."}
	diagnosticHexadecimalDigitExpected     = &message{1125, categoryError, "Hexadecimal digit expected."}
	// TypeScript has no diagnostic for this: it runs out of stack.
	diagnosticNestedTooDeep = &message{0, categoryError, "The configuration is nested too deeply."}
)

func formatMessage(message *message, arguments []string) string {
	var builder strings.Builder
	text := message.text
	for {
		open := strings.IndexByte(text, '{')
		if open < 0 {
			builder.WriteString(text)
			return builder.String()
		}
		closing := strings.IndexByte(text[open:], '}')
		index, err := strconv.Atoi(text[open+1 : open+max(closing, 1)])
		if closing < 0 || err != nil || index >= len(arguments) {
			builder.WriteString(text[:open+1])
			text = text[open+1:]
			continue
		}
		builder.WriteString(text[:open])
		builder.WriteString(arguments[index])
		text = text[open+closing+1:]
	}
}

func newCompilerDiagnostic(message *message, arguments ...string) *Diagnostic {
	return &Diagnostic{Code: message.code, Category: message.category, Text: formatMessage(message, arguments), Start: -1, Length: -1}
}

func newFileDiagnostic(file *sourceFile, start, length int, message *message, arguments ...string) *Diagnostic {
	return &Diagnostic{
		Code:     message.code,
		Category: message.category,
		Text:     formatMessage(message, arguments),
		File:     file.fileName,
		Start:    start,
		Length:   length,
		source:   file,
	}
}

// nodeDiagnostic is createDiagnosticForNodeInSourceFileOrCompilerDiagnostic.
func nodeDiagnostic(file *sourceFile, node *jsonNode, message *message, arguments ...string) *Diagnostic {
	if file == nil || node == nil {
		return newCompilerDiagnostic(message, arguments...)
	}
	return newFileDiagnostic(file, node.start, node.end-node.start, message, arguments...)
}
