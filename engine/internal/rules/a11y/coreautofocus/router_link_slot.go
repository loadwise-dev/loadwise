package coreautofocus

import (
	"slices"
	"strconv"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

var slotNavigation = regexp.MustCompile(`^navigate(?:\(\s*\$event\s*\))?$`)
var majorVersion = regexp.MustCompile(`\d+`)

// The first Vue Router whose link keeps its anchor around the content of its slot. Version 3 drops it around one element.
const routerThatKeepsItsLink = 4

// followsItsLink accepts `<router-link to v-slot="{ navigate }"><span @click="navigate">`: the slot's own function goes
// where the anchor around the element already leads.
func followsItsLink(handler string, context *RuleContext) bool {
	if !slotNavigation.MatchString(handler) {
		return false
	}
	inLink := slices.ContainsFunc(context.Ancestors, func(ancestor *template.MarkupElement) bool {
		return (ancestor.TagName == "router-link" || ancestor.TagName == "RouterLink") && isUsableControl(ancestor)
	})
	return inLink && context.FileSystem != nil && usesLinkKeepingRouter(context)
}

type linkKeepingRouterKey struct{}

func usesLinkKeepingRouter(context *RuleContext) bool {
	file := context.Document.File
	if context.Document.SourcePath != "" {
		file = context.Document.SourcePath
	}
	return context.Document.Memo(linkKeepingRouterKey{}, func() any {
		return secexposure.NearestManifestAnswer(context.FileSystem, file, func(manifest secexposure.Manifest, _ string) (bool, bool) {
			written, declared := secexposure.DeclaredRange(manifest, "vue-router")
			major, err := strconv.Atoi(majorVersion.FindString(written))
			return err == nil && major >= routerThatKeepsItsLink, declared
		})
	}).(bool)
}
