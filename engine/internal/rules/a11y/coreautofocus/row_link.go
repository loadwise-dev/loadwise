package coreautofocus

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A router or history call, or the bare functions that hooks and frameworks give for one.
var routeCall = regexp.MustCompile(`^(?:return\s+|void\s+|await\s+)?(?:this\.)?(?:\$?\w*[rR]outer\??\.(?:push|replace|navigate|navigateByUrl)|\w*[hH]istory\.(?:push|replace)|navigate|goto)\(`)

// The guard written around the navigation that leaves links and buttons alone.
var outsideControlsOnly = regexp.MustCompile(`^if\s*\(\s*!\s*\(*[\w$]+\.target\b[^;{}]*?\.closest\([^()]*\)\s*\)\s*\{?\s*([^{}]+?)\s*;?\s*\}?$`)

// rowDestination is where the click goes when navigating is all it does, "" otherwise.
func rowDestination(statements []string) string {
	statements = slices.DeleteFunc(slices.Clone(statements), func(statement string) bool { return statement == "}" })
	if len(statements) != 1 {
		return ""
	}
	statement := statements[0]
	if guarded := outsideControlsOnly.FindStringSubmatch(statement); guarded != nil {
		statement = guarded[1]
	}
	opening := routeCall.FindString(statement)
	if opening == "" {
		return ""
	}
	argument, after, found := bracketed(statement[len(opening)-1:], '(', ')')
	if !found || strings.Trim(after, "; \t\r\n") != "" || len(splitOutsideBrackets(strings.TrimSuffix(strings.TrimSpace(argument), ","), ",")) != 1 {
		return ""
	}
	return normalizedDestination(argument)
}

var destinationNoise = strings.NewReplacer("this.", "", ".value", "", `"`, "'")

func normalizedDestination(expression string) string {
	return destinationNoise.Replace(strings.Join(strings.Fields(expression), ""))
}

var destinationProps = []string{"href", "to", "routerlink"}

var linkExtras = []string{"state", "queryparams", "fragment"}

// leadsTo reports that the attribute is written with the destination.
func leadsTo(document *template.MarkupDocument, element *template.MarkupElement, name, destination string) bool {
	attribute := template.AttributeNamed(element, name)
	if attribute == nil {
		return false
	}
	written := normalizedDestination(template.WrittenValue(document, attribute))
	if attribute.Value.Kind == template.MarkupValueStatic {
		return destination == "'"+written+"'"
	}
	return written != "" && written == destination
}

// followsRowLink accepts a row whose click only navigates where a link in the row already leads.
func followsRowLink(element *template.MarkupElement, handler string, statements []string, context *RuleContext) bool {
	destination := rowDestination(statements)
	if destination == "" || destination == "'#'" {
		return false
	}
	return (rowHoldsLink(element, destination, context) || tableCellsHoldLink(element, destination, context)) &&
		!namesAnotherItem(element, destination, handler, context)
}

var loopParameters = regexp.MustCompile(`\.(?:map|flatMap)\(\s*\(?([^()=]*?)\)?\s*=>$`)
var loopArrow = regexp.MustCompile(`^\(?[^()=]*\)?\s*=>`)

// namesAnotherItem: a handler declared outside the loop around the row reads its own `item`, not the row's, when the
// destination names one that the row does not pass on.
func namesAnotherItem(element *template.MarkupElement, destination, handler string, context *RuleContext) bool {
	document := context.Document
	if len(context.Ancestors) == 0 || !isScriptFile(document.File) {
		return false
	}
	source := template.TextFrom(document, context.Ancestors[0].Line, context.Ancestors[0].Column)
	source = source[:len(source)-len(template.TextFrom(document, element.Line, element.Column))]
	return slices.ContainsFunc(openBrackets(source), func(open openBracket) bool {
		loop := loopParameters.FindStringSubmatch(source[max(open.at-len(".flatMap"), 0):open.at+1] + loopArrow.FindString(source[open.at+1:]))
		return loop != nil && slices.ContainsFunc(nameOrProperty.FindAllString(loop[1], -1), func(name string) bool {
			return mentionsName(destination, name) && !mentionsName(handler, name)
		})
	})
}

// rowHoldsLink looks inside the element for a link, or a project component that renders one from a prop, that leads to
// the destination whenever the row renders.
func rowHoldsLink(element *template.MarkupElement, destination string, context *RuleContext) bool {
	document := context.Document
	row, ancestors := element, context.Ancestors
	// A surrounding `@if` or `@for` marks every control of an Angular row conditional.
	if element.IsConditional && strings.HasSuffix(document.File, ".html") {
		alone := angularRow(document, element)
		if alone == nil || len(alone.Roots) != 1 {
			return false
		}
		document, row, ancestors = alone, alone.Roots[0], nil
	}
	return rendersInside(row, ancestors, document, func(part *template.MarkupElement, path []*template.MarkupElement) bool {
		// Such a link takes something along that the call does not, or may override what is read here.
		if part.HasSpreadAttributes || hasAnyAttribute(part, linkExtras) {
			return false
		}
		return slices.ContainsFunc(destinationProps, func(name string) bool {
			if !leadsTo(document, part, name, destination) || staysOnClick(part, document) {
				return false
			}
			if isButtonOrLink(part) && !isButton(part) {
				return canDelegateActivation(part, path)
			}
			return !part.IsIntrinsic && rendersLinkFrom(part.TagName, name, context)
		})
	})
}

var cancelledVueClick = regexp.MustCompile(`^(?:@|v-on:)click(?:\.\w+)*\.prevent\b`)

// staysOnClick: a link whose own handler cancels the navigation does something else.
func staysOnClick(link *template.MarkupElement, document *template.MarkupDocument) bool {
	click := template.AttributeNamed(link, "onclick")
	return click != nil && (cancelledVueClick.MatchString(template.TextFrom(document, click.Line, click.Column)) ||
		strings.Contains(handlerSource(document, click), "preventDefault"))
}

var linkTag = regexp.MustCompile(`<(?:a|Link|NuxtLink|RouterLink)\b`)

// What takes a link away from the keyboard, or leaves its rendering to a function.
var unreachableLink = regexp.MustCompile(`\btabIndex=\{?["']?-|\baria-hidden|[\s"']hidden[\s"'=/>]|[\s"']invisible[\s"']|\bcustom\b|\{\.\.\.|preventDefault`)

type linkFromKey struct{ component, prop string }

// rendersLinkFrom reads the component's declaration for a link that takes its destination from the prop and renders
// whenever the prop is given.
func rendersLinkFrom(component, prop string, context *RuleContext) bool {
	return context.Document.Memo(linkFromKey{component, prop}, func() any {
		source := declaredComponent(context.Document.Text, component)
		if source == "" {
			source = declaredComponent(importedSource(component, context), component)
		}
		name := regexp.QuoteMeta(prop)
		// An attribute is written without spaces around the `=`, an assignment with them.
		if template.DynamicPattern(`(?m)(?:^|[;{]|\b(?:const|let|var))\s*` + name + `\s+=\s`).MatchString(source) {
			return false
		}
		takesProp := template.DynamicPattern(`\s(?:href|to)=\{` + name + `\}`)
		return slices.ContainsFunc(linkTag.FindAllStringIndex(source, -1), func(start []int) bool {
			tag := source[start[0]:]
			tag = tag[:contentStart(tag)]
			return takesProp.MatchString(tag) && !unreachableLink.MatchString(tag) && dependsOnlyOn(prop, source[:start[0]])
		})
	}).(bool)
}

var branchWord = regexp.MustCompile(`\b(?:if|switch|for|while)\b`)
var lastExpression = regexp.MustCompile(`(?s)^.*\b(?:return|const|let)\b`)
var renderCondition = regexp.MustCompile(`&&|\|\||\?|<(?:Show|Match|\w*(?:Dialog|Modal|Popover|Menu))\b`)

// dependsOnlyOn reports that nothing but the prop decides whether the code after this one renders: no branch or early
// return stands before it, and no other condition is open around it.
func dependsOnlyOn(prop, before string) bool {
	around := unclosedCode(before)
	if branchWord.MatchString(around) {
		return false
	}
	around = lastExpression.ReplaceAllString(around, "")
	around = regexp.MustCompile(`\{\s*`+regexp.QuoteMeta(prop)+`\s*(?:\?|&&)`).ReplaceAllString(around, "{")
	return !renderCondition.MatchString(around)
}

var rowDefinition = regexp.MustCompile(`\*(?:mat|cdk)RowDef\s*=\s*"\s*let\s+([\w$]+)[^"]*?\bcolumns\s*:?\s*([\w$]+|\[[^\]"]*\])`)
var columnDefinition = regexp.MustCompile(`(?:mat|cdk)ColumnDef\s*=\s*"([\w$-]+)"`)

// tableCellsHoldLink accepts an Angular table row, whose cells are written apart from it: a column the component names
// holds the link for the same row variable.
func tableCellsHoldLink(element *template.MarkupElement, destination string, context *RuleContext) bool {
	document := context.Document
	row := rowDefinition.FindStringSubmatch(angularOpeningTag.FindString(template.TextFrom(document, element.Line, element.Column)))
	if row == nil {
		return false
	}
	columnNames := writtenColumns(row[2], context)
	table := len(context.Ancestors) - 1
	for table >= 0 && !isTable(context.Ancestors[table]) {
		table--
	}
	if columnNames == "" || table < 0 {
		return false
	}
	cellDefinition := regexp.MustCompile(`CellDef\s*=\s*"\s*let\s+` + regexp.QuoteMeta(row[1]) + `\b`)
	return slices.ContainsFunc(template.WalkElements(context.Ancestors[table:table+1]), func(cell *template.MarkupElement) bool {
		source := template.TextFrom(document, cell.Line, cell.Column)
		if !cellDefinition.MatchString(angularOpeningTag.FindString(source)) || !cellLinks(cell, destination, context) {
			return false
		}
		columns := columnDefinition.FindAllStringSubmatch(document.Text[:len(document.Text)-len(source)], -1)
		return columns != nil && regexp.MustCompile(`['"]`+regexp.QuoteMeta(columns[len(columns)-1][1])+`['"]`).MatchString(columnNames)
	})
}

func isTable(element *template.MarkupElement) bool {
	return element.TagName == "table" || element.TagName == "mat-table" || element.TagName == "cdk-table"
}

// writtenColumns is the list of columns a row definition names, when the component only ever gives it that one list.
func writtenColumns(columns string, context *RuleContext) string {
	if strings.HasPrefix(columns, "[") {
		return columns
	}
	script := comment.ReplaceAllString(ComponentScript(context), "")
	given := regexp.MustCompile(`(?:^|[^\w$])`+regexp.QuoteMeta(columns)+`\s*(?::[^=;\n]+)?=[^=>]`).FindAllStringIndex(script, -1)
	if len(given) != 1 {
		return ""
	}
	list, _, _ := bracketed(strings.TrimSpace(script[given[0][1]-1:]), '[', ']')
	return list
}

func cellLinks(cell *template.MarkupElement, destination string, context *RuleContext) bool {
	alone := angularRow(context.Document, cell)
	if alone == nil || len(alone.Roots) != 1 {
		return false
	}
	inCell := *context
	inCell.Document, inCell.Ancestors = alone, nil
	return rowHoldsLink(alone.Roots[0], destination, &inCell)
}
