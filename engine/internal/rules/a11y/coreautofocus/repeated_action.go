package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// repeatedAction says which other part of the page already offers the click's action to the keyboard, "" when none does.
func repeatedAction(element *template.MarkupElement, handler string, context *RuleContext) string {
	document := context.Document
	switch {
	case runsNothing(element, handler, document):
		return "The template names a method without calling it, so the click runs nothing. Check whether the attribute should be removed or the method called."
	case holdsSilentChoice(element, handler, context):
		return "The element holds a radio button or checkbox without a handler of its own. Choosing it from the keyboard sends the click to the element."
	case ownerAnswersKeys(handler, context):
		return "The component around the element is a Tab stop and runs the same function on Enter or Space."
	case repeatsRadioChoice(element, handler, context):
		return "The click only selects the option that the radio button inside the element already selects from the keyboard."
	case holdsLibraryChoice(element, handler, context):
		return "The element holds a radio button or checkbox component without a handler of its own. Choosing it from the keyboard clicks the element too, unless the component keeps its click to itself."
	case followsItsLink(handler, context):
		return "Vue Router wraps the element in a link to the same page, because the router-link around it has no custom prop."
	case containerClick.MatchString(handler):
		return "This is the form field's own container, whose handler only moves focus to the field inside."
	}
	return ""
}

// runsNothing: Angular evaluates `(click)="toggle"` to the method itself and does not call it.
func runsNothing(element *template.MarkupElement, handler string, document *template.MarkupDocument) bool {
	click := template.AttributeNamed(element, "onclick")
	return reference.MatchString(handler) && strings.HasPrefix(template.TextFrom(document, click.Line, click.Column), "(click)")
}

// Angular Material's form field controls implement this method to receive a click on the space around them.
var containerClick = regexp.MustCompile(`\.onContainerClick\(\s*\$event\s*\)\s*;?$`)

// rendersInside searches for a part of the element that is on the page and shown whenever the element is. The path
// leads from the root to the part's parent.
func rendersInside(element *template.MarkupElement, path []*template.MarkupElement, document *template.MarkupDocument, accepts func(part *template.MarkupElement, path []*template.MarkupElement) bool) bool {
	inside := append(path[:len(path):len(path)], element)
	return slices.ContainsFunc(element.Children, func(child *template.MarkupElement) bool {
		return !child.IsConditional && isShownWith(child, document) && (accepts(child, inside) || rendersInside(child, inside, document, accepts))
	})
}

// A handler that looks at what was clicked may leave out the control it holds.
var readsTarget = regexp.MustCompile(`\btarget\b`)

// holdsSilentChoice: a browser fires a click when the arrow keys or Space change a radio button or checkbox. An input
// with no state of its own is only one field of a row that does something else. A library's own checkbox is left out:
// whether its click leaves the component is not known here.
func holdsSilentChoice(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	drawsState := func(part *template.MarkupElement) bool {
		return keyboardInput(part) && template.HasAttribute(part, "checked")
	}
	if !slices.ContainsFunc(template.WalkElements(element.Children), drawsState) {
		return false
	}
	click := template.AttributeNamed(element, "onclick")
	if navigates.MatchString(handler) || disclosureName.MatchString(handler) || readsTarget.MatchString(handler+namedBody(context, handler)) ||
		guardedVueClick.MatchString(template.TextFrom(document, click.Line, click.Column)) {
		return false
	}
	alone := withoutOuterBlocks(element, document)
	return alone != nil && rendersInside(alone, context.Ancestors, document, func(choice *template.MarkupElement, path []*template.MarkupElement) bool {
		return drawsState(choice) && !choice.HasSpreadAttributes && !hasAnyAttribute(choice, ownActionNames) &&
			!outOfKeyboardReach(choice, document) && canDelegateActivation(choice, path) &&
			!slices.ContainsFunc(path[len(context.Ancestors)+1:], mayStopClick)
	})
}

// holdsLibraryChoice is holdsSilentChoice for the checkbox, radio button or switch of a React library, whose click
// bubbles through the components. The click must set a state or be the owner's to decide: any other function may do
// something the choice only happens to stand beside.
func holdsLibraryChoice(element *template.MarkupElement, handler string, context *RuleContext) bool {
	document := context.Document
	click := template.AttributeNamed(element, "onclick")
	if navigates.MatchString(handler) || disclosureName.MatchString(handler) || readsTarget.MatchString(handler+namedBody(context, handler)) ||
		guardedVueClick.MatchString(template.TextFrom(document, click.Line, click.Column)) {
		return false
	}
	called, _, _ := strings.Cut(calledWithoutFlags(handler), "(")
	if !isScriptFile(document.File) || !isOwnersHandler(handler, document) && !setsState.MatchString(called) {
		return false
	}
	return rendersInside(element, context.Ancestors, document, func(choice *template.MarkupElement, path []*template.MarkupElement) bool {
		return isChoiceComponent(choice) && comesFromPackage(choice, context) && template.HasAttribute(choice, "checked") && !choice.HasSpreadAttributes &&
			!hasAnyAttribute(choice, ownActionNames) && !hasAnyAttribute(choice, []string{"readonly", "oncheckedchange", "onvaluechange", "onupdate"}) &&
			!outOfKeyboardReach(choice, document) && canDelegateActivation(withoutSharedDisabled(choice, handler, document), path) &&
			!slices.ContainsFunc(path[len(context.Ancestors)+1:], mayStopClick)
	})
}

// comesFromPackage is whether the component is imported from a package that a manifest above the file declares. A
// component of the project itself may be a picture of a checkbox that the keyboard cannot reach.
func comesFromPackage(component *template.MarkupElement, context *RuleContext) bool {
	document := context.Document
	name, _, _ := strings.Cut(component.TagName, ".")
	if context.FileSystem == nil || !identifier.MatchString(name) {
		return false
	}
	imported := regexp.MustCompile(`(?m)^import\s[^;'"]*\b` + regexp.QuoteMeta(name) + `\b[^;'"]*\sfrom\s+['"]([^'"]+)['"]`).FindStringSubmatch(document.Text)
	if imported == nil {
		return false
	}
	file := document.File
	if document.SourcePath != "" {
		file = document.SourcePath
	}
	return secexposure.NearestManifestAnswer(context.FileSystem, file, func(manifest secexposure.Manifest, _ string) (bool, bool) {
		_, declared := secexposure.DeclaredRange(manifest, system.PackageNameOf(imported[1]))
		return declared, declared
	})
}

// mayStopClick: a component, or an element with a click handler, between a control and the wrapper.
func mayStopClick(step *template.MarkupElement) bool {
	return !step.IsIntrinsic || step.HasSpreadAttributes || slices.ContainsFunc(step.Attributes, func(attribute *template.MarkupAttribute) bool {
		return strings.HasPrefix(attribute.Name, "onclick")
	})
}

var oneCall = regexp.MustCompile(`^(?:return\s+|void\s+)?(?:this\.)?((?:[\w$]+\??\.)*[\w$]+)(?:\?\.)?\((.*)\)$`)

var setsState = regexp.MustCompile(`(?:^|\.)set[A-Z]\w*$`)

// calledWithoutFlags is the only call a handler makes, without the event. A function that takes the event is a click
// handler itself, and a flag beside the event tells its callers apart: `(e) => pick(e, false)` and
// `(event) => pick(event, true)`. Anywhere else a flag is the value the action writes.
func calledWithoutFlags(handler string) string {
	handler = strings.TrimSpace(handler)
	if reference.MatchString(handler) {
		return handler + "()"
	}
	head := arrowHead.FindStringSubmatch(handler)
	if head == nil {
		return ""
	}
	event, _, _ := strings.Cut(strings.TrimSpace(head[1]+head[2]), ":")
	body := strings.TrimSpace(handler[len(head[0]):])
	if inner, block := strings.CutPrefix(body, "{"); block {
		body = strings.TrimSuffix(inner, "}")
	}
	statements := topLevelStatements(body)
	if len(statements) != 1 {
		return ""
	}
	call := oneCall.FindStringSubmatch(statements[0])
	if call == nil {
		return ""
	}
	arguments := splitOutsideBrackets(call[2], ",")
	isEvent := func(argument string) bool { return event != "" && strings.TrimSpace(argument) == event }
	dropsFlags := slices.ContainsFunc(arguments, isEvent) && !setsState.MatchString(call[1])
	arguments = slices.DeleteFunc(arguments, func(argument string) bool {
		flag := strings.TrimSpace(argument)
		return flag == "" || isEvent(argument) || dropsFlags && (flag == "true" || flag == "false")
	})
	return call[1] + "(" + strings.Join(strings.Fields(strings.Join(arguments, ",")), " ") + ")"
}

// ownerAnswersKeys looks for a component around the element that receives the same function as its onClick and is itself
// a Tab stop that runs it on Enter or Space.
func ownerAnswersKeys(handler string, context *RuleContext) bool {
	if !isScriptFile(context.Document.File) {
		return false
	}
	calls := calledWithoutFlags(handler)
	return calls != "" && slices.ContainsFunc(context.Ancestors, func(owner *template.MarkupElement) bool {
		click := template.AttributeNamed(owner, "onclick")
		return !owner.IsIntrinsic && click != nil && calledWithoutFlags(handlerSource(context.Document, click)) == calls &&
			answersOwnClick(owner.TagName, context)
	})
}

type ownClickKey struct{ component string }

var tabStopAttribute = regexp.MustCompile(`\btabIndex=(?:["']0["']|\{[^{}]*\b0\b[^{}]*\})`)
var keyAttribute = regexp.MustCompile(`\bonKey(?:Down|Up|Press)=\{`)

var openingTag = regexp.MustCompile(`<[A-Za-z]`)

// answersOwnClick reads the component's declaration, in this file or the one it is imported from, for one element that
// is a Tab stop and runs onClick on Enter or Space.
func answersOwnClick(component string, context *RuleContext) bool {
	return context.Document.Memo(ownClickKey{component}, func() any {
		source := declaredComponent(context.Document.Text, component)
		if source == "" {
			source = declaredComponent(importedSource(component, context), component)
		}
		return slices.ContainsFunc(openingTag.FindAllStringIndex(source, -1), func(start []int) bool {
			tag := source[start[0]:]
			tag = tag[:contentStart(tag)]
			key := keyAttribute.FindStringIndex(tag)
			return key != nil && tabStopAttribute.MatchString(tag) && answersKeys(tag[key[1]:], "onClick")
		})
	}).(bool)
}

var topLevelDeclaration = regexp.MustCompile(`(?m)^(?:export\b|const\b|let\b|var\b|function\b|class\b|type\b|interface\b|enum\b)`)

// declaredComponent is the text of the only top-level declaration of the name, up to the next one, without comments.
func declaredComponent(source, name string) string {
	declared := regexp.MustCompile(`(?m)^(?:export\s+(?:default\s+)?)?(?:const|let|function|class)\s+` + regexp.QuoteMeta(name) + `\b`)
	found := declared.FindAllStringIndex(source, 2)
	if len(found) != 1 {
		return ""
	}
	body := source[found[0][1]:]
	if next := topLevelDeclaration.FindStringIndex(body); next != nil {
		body = body[:next[0]]
	}
	return comment.ReplaceAllString(body, "")
}

var moduleFiles = []string{".tsx", ".jsx", ".js", "/index.tsx", "/index.jsx", "/index.js"}

// importedSource is the text of the project file the name is imported from by a relative path, "" for any other import.
func importedSource(name string, context *RuleContext) string {
	document := context.Document
	if context.FileSystem == nil || document.SourcePath == "" || !identifier.MatchString(name) {
		return ""
	}
	imported := regexp.MustCompile(`(?m)^import\s[^;'"]*\b` + regexp.QuoteMeta(name) + `\b[^;'"]*\sfrom\s+['"](\.{1,2}/[^'"]+)['"]`).FindStringSubmatch(document.Text)
	if imported == nil {
		return ""
	}
	module := tspath.NormalizePath(tspath.CombinePaths(tspath.GetDirectoryPath(document.SourcePath), imported[1]))
	for _, ending := range moduleFiles {
		if !context.FileSystem.FileExists(module + ending) {
			continue
		}
		source, err := system.ReadBoundedSource(context.FileSystem, module+ending, "Component source")
		if err != nil {
			return ""
		}
		return source
	}
	return ""
}

// The start of a function, method or class field up to its first statement, with its parameters.
var functionHead = regexp.MustCompile(`^\s*(?:(?:export|public|protected|private|async|function|const|let)\s+)*[\w$]+\s*(?::[^=(]*)?(?:=\s*)?` +
	`(?:(?:React\.)?useCallback\(\s*)?(?:async\s*)?(?:function\s*)?\(([^()]*)\)\s*(?::[^={]*)?(?:=>\s*)?\{?`)
var callWithArguments = regexp.MustCompile(`^(?:return\s+|void\s+)?(?:this\.)?([A-Za-z_$][\w$]*)(?:\((.*)\))?$`)

// ownCall is the acting statements of the handler as written, without following a function it calls.
func ownCall(handler string) []string {
	code := strings.TrimSpace(handler)
	code = strings.TrimSpace(code[len(arrowHead.FindString(code)):])
	if strings.HasPrefix(code, "{") && strings.HasSuffix(code, "}") {
		code = code[1 : len(code)-1]
	}
	return actingStatements(code)
}

// ownStatements are the statements a click runs, without those that only handle the event. A call of a function that
// this file or its component script declares is read as what that function does with the arguments.
func ownStatements(handler string, context *RuleContext) []string {
	statements := ownCall(handler)
	if len(statements) != 1 {
		return statements
	}
	call := callWithArguments.FindStringSubmatch(statements[0])
	if call == nil {
		return statements
	}
	body := onlyBody(context, call[1])
	head := functionHead.FindStringSubmatchIndex(body)
	if head == nil {
		return statements
	}
	values := map[string]string{}
	arguments := splitOutsideBrackets(call[2], ",")
	for index, parameter := range strings.Split(body[head[2]:head[3]], ",") {
		name, _, _ := strings.Cut(parameter, ":")
		if index < len(arguments) {
			values[strings.TrimSuffix(strings.TrimSpace(name), "?")] = strings.TrimSpace(arguments[index])
		}
	}
	return actingStatements(replaceNames(body[head[1]:], values))
}

func actingStatements(code string) []string {
	return slices.DeleteFunc(topLevelStatements(comment.ReplaceAllString(code, "")), func(statement string) bool {
		return eventOnlyStatement.MatchString(statement) || innerControlGuard.MatchString(statement)
	})
}

type declaredCountsKey struct{}

// declaredCounts is how many times the file and its component script declare each name as a function, value or method.
func declaredCounts(context *RuleContext) map[string]int {
	return context.Document.Memo(declaredCountsKey{}, func() any {
		source := context.Document.Text + "\n" + ComponentScript(context)
		starts := map[int]string{}
		for _, pattern := range []*regexp.Regexp{declaration, methodHeader} {
			for _, match := range pattern.FindAllStringSubmatchIndex(source, -1) {
				starts[match[4]] = source[match[4]:match[5]]
			}
		}
		counts := map[string]int{}
		for _, name := range starts {
			counts[name]++
		}
		return counts
	}).(map[string]int)
}

// onlyBody is handlerBody for a name declared once. Two components in one file can each declare an `open`.
func onlyBody(context *RuleContext, name string) string {
	if declaredCounts(context)[name] > 1 {
		return ""
	}
	return handlerBody(context, name)
}

var nameOrProperty = regexp.MustCompile(`\.?[A-Za-z_$][\w$]*`)

// replaceNames writes every value where the code uses its name on its own, not as a property. It reads the code once,
// so a value that holds another parameter's name stays as it is.
func replaceNames(code string, values map[string]string) string {
	return nameOrProperty.ReplaceAllStringFunc(code, func(name string) string {
		if value, known := values[name]; known {
			return value
		}
		return name
	})
}
