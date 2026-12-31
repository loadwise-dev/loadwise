package corerules

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A custom element of such a name loads files for a scene, a game or a canvas; it shows none of its children.
var assetContainer = regexp.MustCompile(`(?i)^[a-z][\w.]*-(?:[\w.-]+-)?(?:assets?|preload(?:er)?|sprites?|textures?)$`)

func declaresAsset(context *RuleContext) bool {
	return someElement(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		return !ancestor.IsIntrinsic && assetContainer.MatchString(ancestor.TagName)
	})
}
