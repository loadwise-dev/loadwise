// Port of lib/accessibility/language-tags.ts.
// RFC 5646 §2.1 defines well-formed syntax independently of the current IANA registry. Its reserved and registered
// 4 to 8 letter primary subtags are left out: none is registered, so `lang="english"` is a mistake, not a language.
package template

import (
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
)

var irregularGrandfathered = jsre.MustCompile(`^(?:en-gb-oed|i-(?:ami|bnn|default|enochian|hak|klingon|lux|mingo|navajo|pwn|tao|tay|tsu)|sgn-(?:be-fr|be-nl|ch-de))$`, "i")
var privateUse = jsre.MustCompile(`^x(?:-[a-z0-9]{1,8})+$`, "i")
var languageTag = jsre.MustCompile(`^[a-z]{2,3}(?:-[a-z]{3}){0,3}(?:-[a-z]{4})?(?:-[a-z]{2}|-\d{3})?(?<variants>(?:-(?:[a-z0-9]{5,8}|\d[a-z0-9]{3}))*)(?<extensions>(?:-[0-9a-wy-z](?:-[a-z0-9]{2,8})+)*)(?:-x(?:-[a-z0-9]{1,8})+)?$`, "i")
var nonTagCharacter = jsre.MustCompile(`[^a-z0-9-]`, "i")

func unique(subtags []string) bool {
	seen := jskit.NewSet(subtags...)
	return seen.Len() == len(subtags)
}

// WellFormedLanguageTag is wellFormedLanguageTag.
func WellFormedLanguageTag(tag string) bool {
	if nonTagCharacter.Test(tag) {
		return false
	}
	if irregularGrandfathered.Test(tag) || privateUse.Test(tag) {
		return true
	}
	match := languageTag.Exec(jskit.ToLowerCase(tag))
	if match == nil {
		return false
	}
	variants, _ := match.Named("variants")
	extensions, _ := match.Named("extensions")
	var singletons []string
	for _, part := range strings.Split(extensions, "-") {
		if len(part) == 1 {
			singletons = append(singletons, part)
		}
	}
	return unique(strings.Split(variants, "-")[1:]) && unique(singletons)
}
