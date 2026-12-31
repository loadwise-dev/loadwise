package syntaxops

// The operations as `loadwise fix` calls them in this process. Offsets are bytes here, not the UTF-16 units of the
// wire form.

import (
	"fmt"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

// ImportEdit is one import declaration of a block.
type ImportEdit = importEdit

// contained turns a panic of an operation into its error, as runOperation does for a request.
func contained(name string, failure *error) {
	if recovered := recover(); recovered != nil {
		*failure = fmt.Errorf("the Go engine failed on %s: %v", name, recovered)
	}
}

// Diagnosis holds the messages of a text. A syntax message ends with its line.
type Diagnosis struct{ Syntax, Binding []string }

// Diagnose parses and binds text as its file name says.
func Diagnose(file, text string) (diagnosis Diagnosis, err error) {
	defer contained("diagnostics", &err)
	source := parse(file, text)
	for _, message := range syntaxMessages(source) {
		diagnosis.Syntax = append(diagnosis.Syntax, fmt.Sprintf("%s at line %d", message.Message, message.Line))
	}
	diagnosis.Binding = bindingMessages(source)
	return diagnosis, nil
}

// ImportBlock is the imports of a text that holds nothing else, or nil.
func ImportBlock(text string) (edits []ImportEdit, err error) {
	defer contained("importBlock", &err)
	return parsePureImportBlock(text), nil
}

// ImportMerge is what adding imports to a file takes.
type ImportMerge struct {
	Edits []sitefix.Edit
	// MatchesImport is true when the file already imports from one of the modules.
	MatchesImport bool
	// LeadingHeader is true when the file starts with a shebang or a directive the imports have to follow.
	LeadingHeader bool
}

// MergeImports adds imports to a file's text.
func MergeImports(file, text string, edits []ImportEdit) (merge ImportMerge, err error) {
	defer contained("mergeImports", &err)
	found, err := importMergeOf(mergeImportsInput{File: file, Text: text, Edits: edits})
	return ImportMerge{found.edits, found.matchesImport, found.leadingHeader}, err
}

// TypeRequest asks what the candidate texts add to the type errors of the originals. A nil text is a missing file.
type TypeRequest struct {
	Directory             string
	Originals, Candidates map[string]*string
	// Order lists the candidate files as they are to be reported.
	Order []string
	// Run names one fix run, whose files on disk do not change: what was loaded for it is kept for its next requests.
	Run string
}

// FileMessage is a file and what was found about it.
type FileMessage struct{ File, Message string }

// TypeReport holds the first new error of each file, and why other files could not be checked.
type TypeReport struct{ Errors, Unchecked []FileMessage }

// CheckTypes compares the semantic errors of the files before and after.
func CheckTypes(request TypeRequest) (report TypeReport, err error) {
	defer contained("types", &err)
	input := typesInput{Directory: request.Directory, Run: request.Run}
	for file, text := range request.Originals {
		input.Originals = append(input.Originals, textFile{file, text})
	}
	for _, file := range request.Order {
		input.Candidates = append(input.Candidates, textFile{file, request.Candidates[file]})
	}
	answer, err := types(input)
	if err != nil {
		return report, err
	}
	result := answer.(typesResult)
	for _, refused := range result.Refusals {
		report.Errors = append(report.Errors, FileMessage{refused.File, refused.Diagnostic})
	}
	for _, unchecked := range result.Unchecked {
		report.Unchecked = append(report.Unchecked, FileMessage{unchecked.File, unchecked.Reason})
	}
	return report, nil
}

// StyleOf reads what the style of a file is told from.
func StyleOf(file, text string) (style FileStyle, err error) {
	defer contained("fileStyle", &err)
	// Without a table, an offset stays the byte it is.
	return styleOf(fileStyleInput{file, text}, utf16Offsets{length: len(text), start: len(text)}), nil
}

// FormattedSiblings is text with only those statements of formatted that overlap the range, or false when the two do
// not line up. The range is in UTF-16 units, as a formatter counts.
func FormattedSiblings(file, text, formatted string, rangeStart, rangeEnd int) (spliced string, found bool, err error) {
	defer contained("formatSiblings", &err)
	spliced, found = formattedSiblings(formatSiblingsInput{file, text, formatted, rangeStart, rangeEnd})
	return spliced, found, nil
}

// ProjectReport is an application's own type and declaration check. Roots is nil for a config that cannot be checked.
type ProjectReport struct {
	Roots, Errors []string
	// FirstCode is the TypeScript code of the first error.
	FirstCode int32
}

// ProjectErrors checks the application of a tsconfig with the texts in overrides in place of its files.
func ProjectErrors(config string, overrides map[string]string, run string) (report ProjectReport, err error) {
	defer contained("projectErrors", &err)
	input := projectErrorsInput{Config: config, Run: run}
	for file, text := range overrides {
		input.Overrides = append(input.Overrides, textFile{file, &text})
	}
	answer, err := projectErrors(input)
	if err != nil {
		return report, err
	}
	result := answer.(projectErrorsResult)
	report.Roots = result.Roots
	for _, found := range result.Errors {
		report.Errors = append(report.Errors, found.Message)
	}
	if len(result.Errors) > 0 {
		report.FirstCode = result.Errors[0].Code
	}
	return report, nil
}

// CombineBindings is one text for several removals from the same import or export list, or false when they do not match
// its entries.
func CombineBindings(ruleID, before string, afters []string) (after string, found bool, err error) {
	defer contained("combineBindings", &err)
	answer, err := combineBindings(combineBindingsInput{ruleID, before, afters})
	if err != nil {
		return "", false, err
	}
	combined := answer.(map[string]any)["after"].(*string)
	if combined == nil {
		return "", false, nil
	}
	return *combined, true, nil
}
