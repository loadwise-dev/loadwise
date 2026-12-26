package printer

import (
	"fmt"
	"strings"

	. "github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/loc"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/sourcemap"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/t"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler/internal/transform"
)

type ASTPosition struct {
	Start ASTPoint `json:"start,omitempty"`
	End   ASTPoint `json:"end,omitempty"`
}

type ASTPoint struct {
	Line   int `json:"line,omitempty"`
	Column int `json:"column,omitempty"`
	Offset int `json:"offset,omitempty"`
}

type ASTNode struct {
	Type       string      `json:"type"`
	Name       string      `json:"name"`
	Value      string      `json:"value,omitempty"`
	Attributes []ASTNode   `json:"attributes,omitempty"`
	Directives []ASTNode   `json:"directives,omitempty"`
	Children   []ASTNode   `json:"children,omitempty"`
	Position   ASTPosition `json:"position,omitempty"`

	// Attributes only
	Kind string `json:"kind,omitempty"`
	Raw  string `json:"raw,omitempty"`
}

var jsonEscaper = newJSONEscaper()

func newJSONEscaper() *strings.Replacer {
	pairs := []string{`\`, `\\`, `"`, `\"`}
	short := map[rune]string{'\b': `\b`, '\f': `\f`, '\n': `\n`, '\r': `\r`, '\t': `\t`}
	for character := rune(0); character < 0x20; character++ {
		replacement, ok := short[character]
		if !ok {
			replacement = fmt.Sprintf(`\u%04x`, character)
		}
		pairs = append(pairs, string(character), replacement)
	}
	return strings.NewReplacer(pairs...)
}

func escapeForJSON(value string) string {
	return jsonEscaper.Replace(value)
}

func (n ASTNode) String() string {
	var out strings.Builder
	n.writeTo(&out)
	return out.String()
}

// One builder for the whole tree: joining the string of every child to its parent takes quadratic time and memory.
func (n ASTNode) writeTo(out *strings.Builder) {
	fmt.Fprintf(out, `{"type":"%s"`, n.Type)
	n.writeText(out)
	hasLists := n.Type == "element" || n.Type == "component" || n.Type == "custom-element" || n.Type == "fragment"
	writeNodes(out, "attributes", n.Attributes, hasLists)
	writeNodes(out, "children", n.Children, hasLists)
	n.writePosition(out)
	out.WriteString("}")
}

func (n ASTNode) writeText(out *strings.Builder) {
	if n.Kind != "" {
		fmt.Fprintf(out, `,"kind":"%s"`, n.Kind)
	}
	if n.Name != "" {
		fmt.Fprintf(out, `,"name":"%s"`, escapeForJSON(n.Name))
	} else if n.Type == "fragment" {
		out.WriteString(`,"name":""`)
	}
	if n.Value != "" || n.Type == "attribute" {
		fmt.Fprintf(out, `,"value":"%s"`, escapeForJSON(n.Value))
	}
	if n.Raw != "" || n.Type == "attribute" {
		fmt.Fprintf(out, `,"raw":"%s"`, escapeForJSON(n.Raw))
	}
}

func writeNodes(out *strings.Builder, key string, nodes []ASTNode, writeEmpty bool) {
	if len(nodes) == 0 && !writeEmpty {
		return
	}
	fmt.Fprintf(out, `,"%s":[`, key)
	for i, node := range nodes {
		if i > 0 {
			out.WriteString(",")
		}
		node.writeTo(out)
	}
	out.WriteString("]")
}

func (n ASTNode) writePosition(out *strings.Builder) {
	start, end := n.Position.Start, n.Position.End
	if start.Line == 0 {
		return
	}
	fmt.Fprintf(out, `,"position":{"start":{"line":%d,"column":%d,"offset":%d}`, start.Line, start.Column, start.Offset)
	if end.Line != 0 {
		fmt.Fprintf(out, `,"end":{"line":%d,"column":%d,"offset":%d}`, end.Line, end.Column, end.Offset)
	}
	out.WriteString("}")
}

func PrintToJSON(sourcetext string, n *Node, opts t.ParseOptions) PrintResult {
	p := &printer{
		builder:    sourcemap.MakeChunkBuilder(nil, sourcemap.GenerateLineOffsetTables(sourcetext, len(strings.Split(sourcetext, "\n")))),
		sourcetext: sourcetext,
	}
	root := ASTNode{}
	renderNode(p, &root, n, opts)
	doc := root.Children[0]
	return PrintResult{
		Output: []byte(doc.String()),
	}
}

func locToPoint(p *printer, loc loc.Loc) ASTPoint {
	offset := loc.Start
	info := p.builder.GetLineAndColumnForLocation(loc)
	line := info[0]
	column := info[1]

	return ASTPoint{
		Line:   line,
		Column: column,
		Offset: offset,
	}
}

func positionAt(p *printer, n *Node, opts t.ParseOptions) ASTPosition {
	if !opts.Position {
		return ASTPosition{}
	}

	if len(n.Loc) == 1 {
		s := n.Loc[0]
		start := locToPoint(p, s)

		return ASTPosition{
			Start: start,
		}
	}

	if len(n.Loc) == 2 {
		s := n.Loc[0]
		e := n.Loc[1]
		// `s` and `e` mark the start location of the tag name
		if n.Type == ElementNode {
			// this adjusts `e` to be the last index of the end tag for self-closing tags
			if s.Start == e.Start {
				e.Start = e.Start + len(n.Data) + 2
			} else {
				// this adjusts `e` to be the last index of the end tag for normally closed tags
				e.Start = e.Start + len(n.Data) + 1
			}

			if s.Start != 0 {
				// this adjusts `s` to be the first index of the element tag
				s.Start = s.Start - 1
			}
		}
		start := locToPoint(p, s)
		end := locToPoint(p, e)

		return ASTPosition{
			Start: start,
			End:   end,
		}
	}
	return ASTPosition{}
}

func attrPositionAt(p *printer, n *Attribute, opts t.ParseOptions) ASTPosition {
	if !opts.Position {
		return ASTPosition{}
	}

	k := n.KeyLoc
	start := locToPoint(p, k)

	return ASTPosition{
		Start: start,
	}
}

// Parser recovery may leave an attribute without a complete source range.
// Preserve its parsed value and omit the raw spelling in that case.
func rawAttribute(source string, valueStart, valueLength int) string {
	if valueStart <= 0 || valueStart > len(source) || valueLength > len(source)-valueStart {
		return ""
	}
	start, end := valueStart-1, valueStart+valueLength
	if source[start] == '=' {
		start++
	} else if end < len(source) {
		end++
	} else {
		return ""
	}
	return strings.TrimSpace(source[start:end])
}

func renderNode(p *printer, parent *ASTNode, n *Node, opts t.ParseOptions) {
	isImplicit := false
	for _, a := range n.Attr {
		if transform.IsImplicitNodeMarker(a) {
			isImplicit = true
			break
		}
	}
	hasChildren := n.FirstChild != nil
	if isImplicit {
		if hasChildren {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				renderNode(p, parent, c, opts)
			}
		}
		return
	}
	var node ASTNode

	node.Position = positionAt(p, n, opts)

	if n.Type == ElementNode {
		if n.Expression {
			node.Type = "expression"
		} else {
			node.Name = n.Data
			if n.Component {
				node.Type = "component"
			} else if n.CustomElement {
				node.Type = "custom-element"
			} else if n.Fragment {
				node.Type = "fragment"
			} else {
				node.Type = "element"
			}

			for _, attr := range n.Attr {
				name := attr.Key
				if attr.Namespace != "" {
					name = fmt.Sprintf("%s:%s", attr.Namespace, attr.Key)
				}
				position := attrPositionAt(p, &attr, opts)
				raw := ""
				if attr.Type == QuotedAttribute || attr.Type == TemplateLiteralAttribute {
					raw = rawAttribute(p.sourcetext, attr.ValLoc.Start, len(attr.Val))
				}
				attrNode := ASTNode{
					Type:     "attribute",
					Kind:     attr.Type.String(),
					Position: position,
					Name:     name,
					Value:    attr.Val,
					Raw:      raw,
				}
				node.Attributes = append(node.Attributes, attrNode)
			}
		}
	} else {
		node.Type = n.Type.String()
		if n.Type == TextNode || n.Type == CommentNode || n.Type == DoctypeNode {
			node.Value = n.Data
		}
	}
	if n.Type == FrontmatterNode && hasChildren {
		node.Value = n.FirstChild.Data
	} else {
		if !isImplicit && hasChildren {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				renderNode(p, &node, c, opts)
			}
		}
	}

	parent.Children = append(parent.Children, node)
}
