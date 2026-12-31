package corerules

import (
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// Some components copy their own click handler onto the element they are given, so a tag without the prop still gets
// one: `<PopoverTrigger asChild><Avatar /></PopoverTrigger>`, or `trigger={<Avatar />}`.

var (
	anyTag = regexp.MustCompile(`</?(?:[A-Za-z][\w.]*)?[\s/>]`)
	// These names say that the child is what opens or runs something.
	givesClickByName = regexp.MustCompile(`(?:Trigger|Drop[dD]own|Popover|Popconfirm|Popper|Menu|Slot|Target|Activator|Clickable|Pressable|Confirm|CopyToClipboard)$`)
	givesClickByProp = regexp.MustCompile(`\s(?:asChild|legacyBehavior|passHref)\b|\sas=\{\s*(?:React\.)?Fragment\s*\}|\strigger=[{\["'\s]*click\b`)
	// Up to version 12 the link of Next.js hands its click to any child, later ones only when asked to.
	nextLink   = regexp.MustCompile(`\bimport\s+Link\s+from\s*['"]next/link['"]`)
	heldByProp = regexp.MustCompile(`\b(?i:\w*(?:trigger|activator|anchor|target|opener|toggle|button|control|render|children))\s*=\s*\{\s*(?:\([^()]*\)\s*=>\s*)?\(?\s*$`)
)

// How far before a tag its parent is looked for. A parent further away counts as one that gives nothing.
const parentReach = 4000

// parentMayGiveClick reads what stands around the tag that starts at the offset.
func parentMayGiveClick(source string, start int) bool {
	before := source[max(0, start-parentReach):start]
	if heldByProp.MatchString(before) {
		return true
	}
	parent := enclosingTag(before)
	name := tagName(parent)
	return givesClickByName.MatchString(name) || givesClickByProp.MatchString(parent) || name == "Link" && nextLink.MatchString(source)
}

func tagName(tag string) string {
	return strings.TrimRight(strings.TrimPrefix(anyTag.FindString(tag), "<"), " \t\r\n/>")
}

// enclosingTag is the last opening tag in the text that is still open at its end, "" for none.
func enclosingTag(text string) string {
	var open []string
	for position := 0; position < len(text); {
		found := anyTag.FindStringIndex(text[position:])
		if found == nil {
			break
		}
		start := position + found[0]
		tag := text[start : start+tagLength(text[start:])]
		position = start + len(tag)
		switch {
		case strings.HasPrefix(tag, "</"):
			open = open[:max(0, len(open)-1)]
		case strings.HasSuffix(tag, ">") && !strings.HasSuffix(tag, "/>"):
			open = append(open, tag)
		case !strings.HasSuffix(tag, ">"):
			// The text ends inside this tag, so the element is the value of one of its attributes; read on inside it.
			position = start + found[1] - found[0]
		}
	}
	if len(open) == 0 {
		return ""
	}
	return open[len(open)-1]
}
