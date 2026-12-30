// The values the template parser reads one element into: the frame of an element that is still open, the attributes
// of one start tag, and the observers a caller can supply while the region is parsed.
package template

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// Rules and the tree walks recurse once per nesting level; deeper tags of a pathological file become siblings so the
// recursion stays shallow.
const maxOpenElements = 500

// textTrackedTags are the buttons, and the icon elements whose emptiness decides a button's name.
var textTrackedTags = jskit.NewSet("button", "i", "span", "svg", "g")

// PositionAt maps an offset to its one-based line and column.
type PositionAt func(offset int) LineColumn

// TemplateNestingLimitError is thrown (panicked) when raw HTML analysis exceeds the element nesting limit.
type TemplateNestingLimitError struct{}

func (e *TemplateNestingLimitError) Error() string {
	return "Raw HTML template analysis exceeded its element nesting limit."
}

// openElement is the frame of an element that is still open.
type openElement struct {
	tagName             string
	matchKey            string
	isIntrinsic         bool
	isTransparent       bool
	attributes          []*MarkupAttribute
	hasSpreadAttributes bool
	isConditional       bool
	// isTemplateContent: inside a Svelte snippet or an Angular ng-template, which a component may render, so not known
	// as written.
	isTemplateContent bool
	vuePre            bool
	vueLiteral        bool
	vueLoop           bool
	scopedNames       *jskit.Set[string]
	templateScopes    *jskit.Set[string]
	// staticText is nil where the TS field is undefined.
	staticText            *string
	trackButtonText       bool
	hasPossibleDirectText bool
	// children is shared with the parent frame by a transparent element, as the TS array is.
	children *[]*MarkupElement
	line     int
	column   int
}

// openElementInit is OpenElementInit.
type openElementInit struct {
	tagName             string
	matchKey            string
	offset              int
	attributes          []*MarkupAttribute
	hasSpreadAttributes bool
	isConditional       bool
	isTransparent       bool
	vueLiteral          bool
	scopedNames         []string
}

// rawHtmlAttribute is an element of ParsedAttributes.rawHtml.
type rawHtmlAttribute struct {
	expression *string
	offset     int
}

// parsedAttributes is ParsedAttributes: the attributes of one start tag.
type parsedAttributes struct {
	externalThen        bool
	attributes          []*MarkupAttribute
	tabindex            *MarkupAttribute
	hasSpreadAttributes bool
	isConditional       bool
	isSelfClosing       bool
	vuePre              bool
	next                int
	scopedNames         []string
	vueLoop             bool
	rawHtml             []rawHtmlAttribute
}
