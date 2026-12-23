package source

// Fixes a11y-input-missing-autocomplete on email inputs.

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/a11ycore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	ambiguousPurpose = jsre.MustCompile(
		`confirm|invit|recipient|third[\s_-]*party|admin|search|lookup|colleague|coworker|teammate|friend|other[\s_-]*(?:person|user|email)`,
		"i")
	emailName   = jsre.MustCompile(`^e[-_]?mail(?:[-_]?address)?$`, "i")
	emailLabel  = jsre.MustCompile(`^(?:your\s+)?e-?mail(?:\s+address)?$`, "i")
	neutralCopy = jsre.MustCompile(
		`^(?:(?:your |my )?(?:e-?mail(?: address)?|account|profile)|sign[ -]?(?:in|up)|register|login|save|submit|continue)[:.]?$`,
		"i")
	markupCopy       = jsre.MustCompile(`>([^<]+)`, "g")
	jsxFile          = jsre.MustCompile(`\.[jt]sx$`, "i")
	pathSeparators   = jsre.MustCompile(`[/\\]+`, "")
	inputOpening     = jsre.MustCompile(`^<input(?=[\s/>])`, "i")
	fieldAttributes  = jskit.NewSet("type", "name", "id", "aria-label", "required", "class")
	contextAttribute = jskit.NewSet("title", "aria-label", "name", "id", "action", "role")
)

const autocompleteNote = "Verify that this field collects the user’s own email address before enabling email autofill."

// emailInsertion is the insertionOffset of one file; valid is false where the JavaScript offset is NaN.
type emailInsertion struct {
	offset int
	valid  bool
}

func unclearJsx(node *ast.Node) bool {
	if node.Kind == ast.KindJsxExpression {
		return true
	}
	if node.Kind == ast.KindJsxText {
		if text := jskit.Trim(node.AsJsxText().Text); text != "" {
			return !neutralCopy.Test(text)
		}
	}
	return tsx.ForEachChildUntil(node, unclearJsx)
}

// pagePathSegments names the page by the part of its path below the working or temp directory.
func pagePathSegments(options Options, entry *sitefix.File) []string {
	for _, base := range append([]string{options.Cwd}, options.TempDirs...) {
		relative := options.Path.Relative(options.Cwd, base, entry.Absolute)
		if relative != "" && !system.IsParentRelative(relative) && !options.Path.IsAbsolute(relative) {
			return pathSeparators.Split(relative)
		}
	}
	return pathSeparators.Split(entry.Name)
}

func emailInsertionOffset(fileSystem vfs.FS, options Options, entry *sitefix.File) *emailInsertion {
	for _, segment := range pagePathSegments(options, entry) {
		if ambiguousPurpose.Test(segment) {
			return nil
		}
	}
	if ambiguousPurpose.Test(entry.Text) || template.ServerTemplateMarker.Test(entry.Text) {
		return nil
	}
	jsx := jsxFile.Test(entry.Name)
	if jsx {
		if entry.Source == nil || unclearJsx(entry.Source.AsNode()) {
			return nil
		}
	} else if !htmlFile.Test(entry.Name) || isAngularTemplate(fileSystem, entry.Absolute) {
		return nil
	}
	if !jsx {
		for _, match := range markupCopy.All(">" + entry.Text) {
			group, _ := match.Group(1)
			if copy := jskit.Trim(group); copy != "" && !neutralCopy.Test(copy) {
				return nil
			}
		}
	}
	var document *template.MarkupDocument
	if jsx {
		document = a11ycore.JSXDocument(entry.Source, entry.Name)
	} else {
		document = template.TemplateDocument(entry.Name, entry.Text, template.DialectHTML, nil)
	}
	var insertion *emailInsertion
	for _, element := range template.WalkElements(document.Roots) {
		names := make([]string, len(element.Attributes))
		distinct := jskit.NewSet[string]()
		for index, attribute := range element.Attributes {
			names[index] = attribute.Name
			distinct.Add(attribute.Name)
		}
		if !element.IsIntrinsic || element.HasSpreadAttributes || element.IsConditional ||
			element.TagName == "script" || element.TagName == "template" || distinct.Len() != len(names) {
			return nil
		}
		for _, attribute := range element.Attributes {
			if attribute.Value.Kind == template.MarkupValueDynamic || strings.HasPrefix(attribute.Name, "on") {
				return nil
			}
		}
		if element.TagName != "input" && hasContextualCopy(element) {
			return nil
		}
		if element.TagName == "form" {
			if value, ok := template.StaticAttributeText(element, "autocomplete"); ok &&
				jskit.ToLowerCase(jskit.Trim(value)) == "off" {
				return nil
			}
		}
		if inputType, ok := template.StaticAttributeText(element, "type"); element.TagName != "input" || !ok ||
			jskit.ToLowerCase(inputType) != "email" {
			continue
		}
		if insertion != nil {
			return nil
		}
		for _, name := range names {
			if !fieldAttributes.Has(name) {
				return nil
			}
		}
		name, _ := template.StaticAttributeText(element, "name")
		label, _ := template.StaticAttributeText(element, "aria-label")
		if !emailName.Test(name) || !emailLabel.Test(jskit.Trim(label)) {
			return nil
		}
		if id, ok := template.StaticAttributeText(element, "id"); ok && !emailName.Test(id) {
			return nil
		}
		offset, valid := lineOffset(entry, element.Line, element.Column)
		insertion = &emailInsertion{offset: offset, valid: valid}
	}
	return insertion
}

func emailAutocomplete(fileSystem vfs.FS, options Options) sitefix.Builder {
	insertions := &fileIndex[*emailInsertion]{build: func(entry *sitefix.File) *emailInsertion {
		return emailInsertionOffset(fileSystem, options, entry)
	}}
	return func(input sitefix.Input) *sitefix.Result {
		file, _ := input.Finding.Get("file").(string)
		line, _ := input.Finding.Int("line")
		column, _ := input.Finding.Int("column")
		if file == "" || line == 0 || column == 0 || input.File == nil {
			return nil
		}
		insertion := insertions.of(input.File)
		if insertion == nil || !insertion.valid {
			return nil
		}
		if offset, ok := lineOffset(input.File, line, column); !ok || offset != insertion.offset {
			return nil
		}
		rest := textFrom(input.File.Text, insertion.offset)
		if !inputOpening.Test(rest[:tsx.ByteOffset(rest, 7)]) {
			return nil
		}
		at := insertion.offset + len("<input")
		attribute := ` autocomplete="email"`
		if jsxFile.Test(file) {
			attribute = ` autoComplete="email"`
		}
		return &sitefix.Result{
			Edits:                     []sitefix.Edit{{Start: at, End: at, NewText: attribute}},
			Note:                      autocompleteNote,
			RequiresExplicitSelection: true,
		}
	}
}

// hasContextualCopy: a context attribute holds dynamic text or wording that may say what an email is for.
func hasContextualCopy(element *template.MarkupElement) bool {
	for _, attribute := range element.Attributes {
		if contextAttribute.Has(attribute.Name) && (attribute.Value.Kind != template.MarkupValueStatic ||
			!neutralCopy.Test(jskit.Trim(attribute.Value.Text))) {
			return true
		}
	}
	return false
}
