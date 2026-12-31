package template

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const astroMaximumMarkupDepth = 500
const astroErrorSeverity = 1

var astroContentDirectives = jskit.NewSet("set:html", "set:text")

// astroPoint is Point of @astrojs/compiler/types.
type astroPoint struct {
	Line   int
	Column int
}

// astroPosition is Position of @astrojs/compiler/types; only the start is read.
type astroPosition struct {
	Start *astroPoint
}

// astroAttribute is AttributeNode of @astrojs/compiler/types; Kind is one of "quoted", "empty", "expression",
// "shorthand", "spread" and "template-literal".
type astroAttribute struct {
	Kind     string
	Name     string
	Value    string
	Position *astroPosition
}

// astroNode is Node of @astrojs/compiler/types; Type is one of "element", "component", "custom-element", "fragment",
// "expression", "text" and the node types the document ignores.
type astroNode struct {
	Type       string
	Name       string
	Value      string
	Attributes []astroAttribute
	Children   []*astroNode
	Position   *astroPosition
}

// astroDiagnostic is DiagnosticMessage of @astrojs/compiler/types; only the severity is read.
type astroDiagnostic struct {
	Severity int
}

// astroParseResult is ParseResult of @astrojs/compiler/types.
type astroParseResult struct {
	Root        *astroNode `json:"ast"`
	Diagnostics []astroDiagnostic
}

func astroContentDirective(attributes []astroAttribute) string {
	for _, attribute := range attributes {
		if name := jskit.ToLowerCase(attribute.Name); astroContentDirectives.Has(name) {
			return name
		}
	}
	return ""
}

// opaqueMarkup: flow across an expression or a component is unknown. Keep its position in the outline without exposing
// any attributes or descendants to static rules.
func opaqueMarkup(point *astroPoint) []*MarkupElement {
	if point == nil || point.Line < 1 || point.Column < 1 {
		return nil
	}
	return []*MarkupElement{
		{
			TagName:             "astro-opaque",
			IsIntrinsic:         false,
			Attributes:          []*MarkupAttribute{},
			HasSpreadAttributes: false,
			MayContainLabels:    true,
			Children:            []*MarkupElement{},
			Line:                point.Line,
			Column:              point.Column,
		},
	}
}

// The Node planner parses Astro with @astrojs/compiler/sync. Only an explicit null represents a parse failure.
func parseTemplate(fileSystem vfs.FS, file string) *astroParseResult {
	raw, sent := scanservice.ParsedDocument(rule.ScanOf(fileSystem), "astro", file)
	if !sent {
		panic(fmt.Errorf("missing Astro parse result for %s", file))
	}
	var parsed *astroParseResult
	if err := json.Unmarshal(raw, &parsed); err != nil {
		panic(err)
	}
	if parsed != nil && parsed.Root == nil {
		panic(fmt.Errorf("missing Astro root for %s", file))
	}
	return parsed
}

// columnCursor finds the byte offset of a column by going on from the previous one of the same line. Counting every
// column from the start of the line takes quadratic time on a large file written on one line.
type columnCursor struct {
	text                 string
	line, column, offset int
}

func (cursor *columnCursor) byteOffset(lineStart, line, column int) int {
	if line != cursor.line || column < cursor.column {
		cursor.line, cursor.column, cursor.offset = line, 0, lineStart
	}
	cursor.offset += tsx.ByteOffset(cursor.text[cursor.offset:], column-cursor.column)
	cursor.column = column
	return cursor.offset
}

// firstPointInside is where the first attribute or child of an element starts, nil when none has a position.
func firstPointInside(node *astroNode) *astroPoint {
	for _, attribute := range node.Attributes {
		if attribute.Position != nil && attribute.Position.Start != nil {
			return attribute.Position.Start
		}
	}
	for _, child := range node.Children {
		if child.Position != nil && child.Position.Start != nil {
			return child.Position.Start
		}
	}
	return nil
}

// lastOpeningTagIndex is the offset of the last `<name` in the text, in any case, or -1.
func lastOpeningTagIndex(text string, name string) int {
	for index := strings.LastIndexByte(text, '<'); index >= 0; index = strings.LastIndexByte(text[:index], '<') {
		nameEnd := index + 1 + len(name)
		if nameEnd <= len(text) && asciiEqualFold(text[index+1:nameEnd], name) {
			return index
		}
	}
	return -1
}

// AstroDocument is astroDocument; nil where the TS returns undefined.
func AstroDocument(fileSystem vfs.FS, file string, text string) *MarkupDocument {
	parsed := parseTemplate(fileSystem, file)
	if parsed == nil {
		return nil
	}
	for _, diagnostic := range parsed.Diagnostics {
		if diagnostic.Severity == astroErrorSeverity {
			return nil
		}
	}
	lineStarts := LineStartOffsets(text)

	columns := columnCursor{text: text}

	// The parser can add implicit HTML nodes. Use only locations that correspond to an actual token in the file.
	location := func(point *astroPoint, token string) (LineColumn, bool) {
		if point == nil || point.Line < 1 || point.Column < 1 {
			return LineColumn{}, false
		}
		if point.Line-1 >= len(lineStarts) {
			return LineColumn{}, false
		}
		start := lineStarts[point.Line-1]
		if !hasPrefixAt(text, token, columns.byteOffset(start, point.Line, point.Column-1)) {
			return LineColumn{}, false
		}
		return LineColumn{Line: point.Line, Column: point.Column}, true
	}

	var staticElements func(nodes []*astroNode, depth int) []*MarkupElement
	var staticNode func(node *astroNode, depth int) []*MarkupElement
	var staticChildren func(node *astroNode, depth int, directive string) []*MarkupElement
	var staticElement func(node *astroNode, elementLocation LineColumn, depth int) *MarkupElement

	startOf := func(node *astroNode) *astroPoint {
		if node.Position == nil {
			return nil
		}
		return node.Position.Start
	}

	// The compiler leaves out the position of an <html> element whose page also writes a <head>. The tag is the last
	// one written before the first thing it holds.
	writtenHtmlTag := func(node *astroNode) (LineColumn, bool) {
		following := firstPointInside(node)
		if following == nil || following.Line < 1 || following.Line > len(lineStarts) || following.Column < 1 {
			return LineColumn{}, false
		}
		before := text[:min(columns.byteOffset(lineStarts[following.Line-1], following.Line, following.Column-1), len(text))]
		tag := lastOpeningTagIndex(before, "html")
		if tag < 0 {
			return LineColumn{}, false
		}
		line := sort.SearchInts(lineStarts, tag+1)
		return LineColumn{Line: line, Column: jskit.Length(text[lineStarts[line-1]:tag]) + 1}, true
	}

	staticElements = func(nodes []*astroNode, depth int) []*MarkupElement {
		if depth > astroMaximumMarkupDepth {
			return nil
		}
		elements := []*MarkupElement{}
		for _, node := range nodes {
			elements = append(elements, staticNode(node, depth)...)
		}
		return elements
	}

	staticNode = func(node *astroNode, depth int) []*MarkupElement {
		switch node.Type {
		case "expression", "component", "custom-element":
			return opaqueMarkup(startOf(node))
		case "fragment":
			return staticChildren(node, depth, astroContentDirective(node.Attributes))
		case "element":
			if !isIntrinsicTagName(jskit.ToLowerCase(node.Name)) {
				return opaqueMarkup(startOf(node))
			}
			elementLocation, found := location(startOf(node), "<"+node.Name)
			if start := startOf(node); !found && start == nil && jskit.ToLowerCase(node.Name) == "html" {
				elementLocation, found = writtenHtmlTag(node)
			} else if !found && start != nil {
				// An element without an end tag is placed at its name, one past the bracket.
				elementLocation, found = location(&astroPoint{Line: start.Line, Column: start.Column - 1}, "<"+node.Name)
			}
			if !found {
				return nil
			}
			return []*MarkupElement{staticElement(node, elementLocation, depth)}
		default:
			return nil
		}
	}

	staticChildren = func(node *astroNode, depth int, directive string) []*MarkupElement {
		if directive == "set:html" {
			return opaqueMarkup(startOf(node))
		}
		if directive == "set:text" {
			return []*MarkupElement{}
		}
		return staticElements(node.Children, depth+1)
	}

	staticElement = func(node *astroNode, elementLocation LineColumn, depth int) *MarkupElement {
		attributes := []*MarkupAttribute{}
		tagName := jskit.ToLowerCase(node.Name)
		hasSpreadAttributes := false
		for _, attribute := range node.Attributes {
			var attributePoint *astroPoint
			if attribute.Position != nil {
				attributePoint = attribute.Position.Start
			}
			at, found := location(attributePoint, attribute.Name)
			if attribute.Kind == "spread" || !found {
				hasSpreadAttributes = true
				continue
			}
			// The compiler includes inner whitespace in the name and starts the column just after the opening brace.
			name := attribute.Name
			if attribute.Kind == "shorthand" {
				name = jskit.Trim(attribute.Name)
			}
			if jskit.ToLowerCase(name) == "onclick" && (attribute.Kind == "quoted" || attribute.Kind == "empty") {
				click := normalizeAttribute(DialectHTML, name, attribute.Value, false)
				if click.kind == normalizedAttributeKind {
					attributes = append(attributes, &MarkupAttribute{
						Name:            click.name,
						Value:           click.value,
						NonActivating:   click.nonActivating,
						PreventsDefault: click.preventsDefault,
						TwoWayBinding:   click.twoWayBinding,
						Line:            at.Line,
						Column:          at.Column,
					})
				}
				continue
			}
			value := MarkupAttributeValue{Kind: MarkupValueDynamic}
			if attribute.Kind == "quoted" || attribute.Kind == "empty" {
				value = MarkupAttributeValue{Kind: MarkupValueStatic, Text: attribute.Value}
			}
			attributes = append(attributes, &MarkupAttribute{Name: jskit.ToLowerCase(name), Value: value, Line: at.Line, Column: at.Column})
		}
		directive := astroContentDirective(node.Attributes)
		var staticText *string
		everyChildIsText := true
		hasElementChild := false
		hasNonBlankText := false
		for _, child := range node.Children {
			if child.Type != "text" {
				everyChildIsText = false
			}
			if child.Type == "element" {
				hasElementChild = true
			}
			if child.Type == "text" && jskit.Trim(child.Value) != "" {
				hasNonBlankText = true
			}
		}
		if directive == "" && (tagName == "a" || tagName == "title" || tagName == "caption") && everyChildIsText {
			var joined strings.Builder
			for _, child := range node.Children {
				joined.WriteString(child.Value)
			}
			text := joined.String()
			staticText = &text
		}
		// Only element children are evidence of an icon-only button; an expression child stays an opaque element, which
		// keeps a button it may name unreported, and an Astro button with no children at all stays open.
		hasOnlyElementChildren := directive == "" &&
			textTrackedTags.Has(tagName) &&
			(tagName != "button" || hasElementChild) &&
			!hasNonBlankText
		return &MarkupElement{
			TagName:                tagName,
			IsIntrinsic:            true,
			Attributes:             attributes,
			HasSpreadAttributes:    hasSpreadAttributes,
			StaticText:             staticText,
			HasOnlyElementChildren: hasOnlyElementChildren,
			Children:               staticChildren(node, depth, directive),
			Line:                   elementLocation.Line,
			Column:                 elementLocation.Column,
		}
	}

	return &MarkupDocument{File: file, Text: text, Roots: staticElements(parsed.Root.Children, 0)}
}
