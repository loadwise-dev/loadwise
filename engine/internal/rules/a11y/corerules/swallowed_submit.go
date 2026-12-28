package corerules

import (
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

const swallowedSubmitReason = "Angular's form directive cancels this form's submit and no submit handler is attached, and Enter cannot reach a side action through this button, so the missing type changes nothing."

// How far above a component its declaring module is looked for, and the root of its package.
const (
	moduleSearchDepth  = 4
	packageSearchDepth = 12
)

// What makes the cancelled submit visible all the same: a flag that shows errors, or a class that reads the event.
var submitReaction = regexp.MustCompile(`(?i)\bsubmitted\b|ng-submitted|ngSubmit|<mat-form-field|FormSubmittedEvent|updateOn['"]?\s*:\s*['"]submit`)

// A class that listens to the browser's own event: `@HostListener('submit')`, `fromEvent(form, 'submit')`.
var submitListener = regexp.MustCompile(`['"\x60](?:[\w-]+:)?submit['"\x60]`)

// Attributes of a form that no directive with a submit listener of its own hides behind.
var knownFormAttribute = regexp.MustCompile(`^(?:name|class|id|novalidate|autocomplete|role|style|method|title|tabindex|ngForm|i18n[\w-]*|aria-[\w-]+|data-[\w-]+|#[\w$]+|\*ng(?:If|For)|` +
	`\((?:key|mouse|focus|blur|change|click|input|reset)[\w.]*\)|\[(?:class|style|attr)(?:\.[\w.%-]+)?\]|\[(?:ngClass|ngStyle|id|hidden|formGroup)\])$`)
var writtenAttribute = regexp.MustCompile(`\s([^\s=<>"'/]+)(?:\s*=\s*(?:"[^"]*"|'[^']*'))?`)
var globalStylesheet = regexp.MustCompile(`^styles\.(?:css|scss|sass|less)$`)

var formsModuleName = regexp.MustCompile(`\b(?:Reactive)?FormsModule\b`)
var importsArray = regexp.MustCompile(`\bimports\s*:\s*\[((?:[^\[\]]|\[[^\[\]]*\])*)\]`)
var declarationsArray = regexp.MustCompile(`\bdeclarations\s*:\s*\[((?:[^\[\]]|\[[^\[\]]*\])*)\]`)
var exportedClass = regexp.MustCompile(`(?s)@Component\(.*?\bexport\s+(?:default\s+)?(?:abstract\s+)?class\s+([\w$]+)`)

var structuralDirective = regexp.MustCompile(`\s\*[\w-]+`)
var blockNoise = regexp.MustCompile(`(?s)<!--.*?-->|\{\{.*?\}\}|<(?:[^<>"']|"[^"]*"|'[^']*')*>`)

// swallowsSubmit is true for a typeless button whose submit Angular swallows: its click does only its own work, and
// Enter either belongs to another button or runs the form's main action.
func swallowsSubmit(button, form *template.MarkupElement, click *template.MarkupAttribute, context *RuleContext) bool {
	document := context.Document
	method, _ := template.StaticAttributeText(form, "method")
	// NgForm lets a dialog form submit, which closes the dialog.
	if !angularCancelsSubmit(form, click, document) || template.HasAttribute(form, "action") ||
		template.HasAttribute(form, "method") && !strings.EqualFold(method, "get") && !strings.EqualFold(method, "post") {
		return false
	}
	class := templateOwner(context)
	if class == "" || submitReaction.MatchString(document.Text) || submitReaction.MatchString(class) ||
		submitListener.MatchString(class) || !hasKnownAttributesOnly(form, document) || submitIsHeardAbove(form, context) {
		return false
	}
	if !isMainAction(button, click, document) &&
		(!followsSubmitControl(button, form, document) && !standsWithoutFields(button, form, document) || showsErrorsElsewhere(form, context)) {
		return false
	}
	return hasFormDirective(form, class, context)
}

type templateOwnerKey struct{}

// templateOwner is the code of the one component that names this template, or "" when it is not beside it.
func templateOwner(context *RuleContext) string {
	document := context.Document
	return document.Memo(templateOwnerKey{}, func() any {
		stem, found := strings.CutSuffix(document.File, ".html")
		if !found || context.FileSystem == nil || !isAbsolutePath(document.File) {
			return ""
		}
		text, _ := context.FileSystem.ReadFile(stem + ".ts")
		source := withoutComments(text)
		if strings.Count(source, "@Component(") != 1 || !namesTemplate(source, tspath.GetBaseFileName(tspath.NormalizeSlashes(document.File))) {
			return ""
		}
		return source
	}).(string)
}

// namesTemplate accepts './name.html' and 'name.html', which Angular reads alike.
func namesTemplate(source, name string) bool {
	return slices.ContainsFunc([]string{"/", "'", "\"", "`"}, func(before string) bool { return strings.Contains(source, before+name) })
}

func hasKnownAttributesOnly(form *template.MarkupElement, document *template.MarkupDocument) bool {
	tag := formOpeningTag.FindString(template.TextFrom(document, form.Line, form.Column))
	return tag != "" && !slices.ContainsFunc(writtenAttribute.FindAllStringSubmatch(tag, -1), func(attribute []string) bool {
		return !knownFormAttribute.MatchString(attribute[1])
	})
}

// submitIsHeardAbove: the submit event bubbles even though its default action is cancelled.
func submitIsHeardAbove(form *template.MarkupElement, context *RuleContext) bool {
	return slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		return ancestor != form && submitHandler(ancestor) != nil
	})
}

type outsideReactionKey struct{}

type outsideReaction struct{ styled, material bool }

// showsErrorsElsewhere: after any submit the application's stylesheet marks the invalid fields, or Material does so in
// the fields of a child component.
func showsErrorsElsewhere(form *template.MarkupElement, context *RuleContext) bool {
	reaction := context.Document.Memo(outsideReactionKey{}, func() any { return readOutsideReaction(context) }).(outsideReaction)
	return reaction.styled || reaction.material && slices.ContainsFunc(template.WalkElements(form.Children), isComponentElement)
}

// readOutsideReaction looks beside and above the template, up to the package that holds it.
func readOutsideReaction(context *RuleContext) outsideReaction {
	var reaction outsideReaction
	file := tspath.NormalizeSlashes(context.Document.File)
	stem := strings.TrimSuffix(tspath.GetBaseFileName(file), ".html")
	directory := tspath.GetDirectoryPath(file)
	for range packageSearchDepth {
		for _, name := range context.FileSystem.GetAccessibleEntries(directory).Files {
			if globalStylesheet.MatchString(name) || strings.HasPrefix(name, stem+".") && bracedStylesheet.MatchString(name) {
				text, _ := context.FileSystem.ReadFile(tspath.CombinePaths(directory, name))
				reaction.styled = reaction.styled || strings.Contains(text, "ng-submitted")
			}
		}
		if manifest, found := context.FileSystem.ReadFile(tspath.CombinePaths(directory, "package.json")); found {
			reaction.material = isDependency(manifest, "@angular/material")
			return reaction
		}
		directory = tspath.GetDirectoryPath(directory)
	}
	return reaction
}

func isComponentElement(element *template.MarkupElement) bool {
	return strings.Contains(element.TagName, "-") && !strings.HasPrefix(element.TagName, "ng-")
}

// followsSubmitControl: an earlier submit button that is rendered whenever this one is takes Enter instead of it.
func followsSubmitControl(button, form *template.MarkupElement, document *template.MarkupDocument) bool {
	conditions := conditionalAncestors(button, form, document)
	for _, control := range template.WalkElements(form.Children) {
		if control == button {
			return false
		}
		if !surelySubmits(control) || hasStructuralDirective(control, document) || !sharesBlock(control, button, document) {
			continue
		}
		if !slices.ContainsFunc(conditionalAncestors(control, form, document), func(condition *template.MarkupElement) bool {
			return !slices.Contains(conditions, condition)
		}) {
			return true
		}
	}
	return false
}

// surelySubmits leaves out a computed type, which may be "button", and a control that belongs to another form.
func surelySubmits(control *template.MarkupElement) bool {
	return maySubmit(control) && !template.HasAttribute(control, "form") &&
		(!template.HasAttribute(control, "type") || template.IsStaticValue(control, "type", "submit") || template.IsStaticValue(control, "type", "image"))
}

// hasStructuralDirective reads the written tag, because the element model drops `*ngFor` and its like.
func hasStructuralDirective(element *template.MarkupElement, document *template.MarkupDocument) bool {
	return element.TagName == "ng-template" ||
		structuralDirective.MatchString(writtenTag.FindString(template.TextFrom(document, element.Line, element.Column)))
}

// conditionalAncestors are the elements between the form and the target that may not be rendered. A component, such as a
// tab, decides itself whether it renders its content.
func conditionalAncestors(target, form *template.MarkupElement, document *template.MarkupDocument) []*template.MarkupElement {
	var conditional []*template.MarkupElement
	for _, candidate := range template.WalkElements(form.Children) {
		if candidate != target && (isComponentElement(candidate) || hasStructuralDirective(candidate, document)) && slices.Contains(template.WalkElements(candidate.Children), target) {
			conditional = append(conditional, candidate)
		}
	}
	return conditional
}

// sharesBlock is false when an `@if` or `@for` block that holds the earlier element closes before the later one.
func sharesBlock(earlier, later *template.MarkupElement, document *template.MarkupDocument) bool {
	rest := template.TextFrom(document, earlier.Line, earlier.Column)
	after := template.TextFrom(document, later.Line, later.Column)
	if len(after) > len(rest) {
		return false
	}
	depth := 0
	for _, character := range blockNoise.ReplaceAllString(rest[:len(rest)-len(after)], " ") {
		switch character {
		case '{':
			depth++
		case '}':
			depth--
		}
		if depth < 0 {
			return false
		}
	}
	return true
}

type formsImportKey struct{}

// hasFormDirective: the form itself binds or exports the directive, or the component's imports bring it.
func hasFormDirective(form *template.MarkupElement, class string, context *RuleContext) bool {
	document := context.Document
	tag := formOpeningTag.FindString(template.TextFrom(document, form.Line, form.Column))
	if angularFormName.MatchString(tag) {
		return true
	}
	return document.Memo(formsImportKey{}, func() any {
		return importsForms(class) || declaringModuleImportsForms(class, context)
	}).(bool)
}

// importsForms reads code without comments. The module's name counts only in a file that takes it from Angular.
func importsForms(source string) bool {
	return strings.Contains(source, "@angular/forms") && slices.ContainsFunc(importsArray.FindAllStringSubmatch(source, -1), func(found []string) bool {
		return formsModuleName.MatchString(found[1])
	})
}

// declaringModuleImportsForms reads the NgModules beside and above the component for the one that declares it.
func declaringModuleImportsForms(class string, context *RuleContext) bool {
	name := exportedClass.FindStringSubmatch(class)
	if name == nil {
		return false
	}
	declared := regexp.MustCompile(`(?:^|[^\w$])` + regexp.QuoteMeta(name[1]) + `(?:[^\w$]|$)`)
	directory := tspath.GetDirectoryPath(tspath.NormalizeSlashes(context.Document.File))
	for range moduleSearchDepth {
		for _, file := range context.FileSystem.GetAccessibleEntries(directory).Files {
			if !strings.HasSuffix(file, ".module.ts") {
				continue
			}
			text, _ := context.FileSystem.ReadFile(tspath.CombinePaths(directory, file))
			source := withoutComments(text)
			if slices.ContainsFunc(declarationsArray.FindAllStringSubmatch(source, -1), func(found []string) bool {
				return declared.MatchString(found[1])
			}) {
				return strings.Count(source, "@NgModule(") == 1 && importsForms(source)
			}
		}
		directory = tspath.GetDirectoryPath(directory)
	}
	return false
}
