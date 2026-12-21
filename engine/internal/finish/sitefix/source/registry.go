// Package source holds the Go ports of the performance, reliability, security and accessibility site-fix builders that
// performance/site-fix.ts registers.
package source

import (
	"maps"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/frontend"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/integrity"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/queryloops"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/secinput"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/serviceloops"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/shapes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/smallfixes"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/syncio"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/typeorm"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/writes"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Options are inputs a builder needs beyond the finding object.
type Options struct {
	// ComparisonProof supplies the secret-comparison proof; without it that rule builds no fix, as with Go engine
	// findings in JavaScript.
	ComparisonProof ComparisonProof
	// FS reads the sibling scripts that make an HTML file an Angular template, and the workspace an HTML check
	// consults. Without it the HTML builders that need it are left out of the registry.
	FS vfs.FS
	// Cwd is process.cwd(), against which relative finding paths resolve. TempDirs are os.tmpdir() and its real path:
	// the email autofill fix reads a page's purpose from its path below the first of Cwd and TempDirs that holds it.
	Cwd      string
	TempDirs []string
	// Path is the node:path flavor of the run.
	Path nodepath.Flavor
}

// Builders returns the ported builders that need no file system, by rule id.
func Builders() sitefix.Registry { return BuildersWith(Options{}) }

// BuildersWith returns the ported builders by rule id. Some builders cache a per-file index, so build one registry
// per run.
func BuildersWith(options Options) sitefix.Registry {
	registry := sitefix.Registry{
		"array-repeated-membership":          membershipFix,
		"array-repeated-find":                findFix,
		"filter-for-existence":               filterExistenceFix,
		"numeric-sort-for-extreme":           sortExtremeFix,
		"reduce-copy-accumulator":            reduceCopyFix,
		"loop-copy-accumulator":              loopCopyFix,
		"rebuild-lookup-in-loop":             rebuildLookupFix,
		"promise-combinator-serial-await":    promiseCombinatorFix,
		"known-reads-awaited-serially":       knownReadsFix,
		"serial-awaits-in-literal":           serialLiteralBuilder(options.FS),
		"async-route-unhandled-rejection":    asyncRouteFix,
		"async-callback-unhandled-rejection": asyncCallbackFix,
		"promise-return-escapes-catch":       returnAwaitFix,
		"floating-promise":                   floatingPromiseFix,
		"http-call-without-timeout":          timeoutFix,
		"index-redundant-prefix":             redundantPrefixFix,
		"pg-transaction-on-pool":             transactionOnPool,
		"unreachable-code":                   unreachableFix,
		"secret-compared-non-constant-time":  secretComparisonFix(options.ComparisonProof),
		"a11y-invalid-aria":                  ariaTypo,
		"a11y-button-missing-type":           buttonTypeFix,
	}
	if options.FS != nil {
		registry["a11y-html-missing-lang"] = languageFix(options.FS)
		registry["a11y-html-invalid-lang"] = languageSeparatorFix(options.FS)
		registry["a11y-positive-tabindex"] = positiveTabIndex(options.FS)
		registry["a11y-viewport-zoom-disabled"] = viewportZoom(options.FS)
		registry["a11y-media-autoplay"] = autoplayFix(options.FS)
		registry["a11y-input-missing-autocomplete"] = emailAutocomplete(options.FS, options)
	}
	maps.Copy(registry, serviceloops.Builders())
	maps.Copy(registry, rel.Builders())
	registry["throw-non-error"] = rel.ThrowStringFix(func(file string) string {
		return options.Path.Relative(options.Cwd, options.Cwd, file)
	})
	maps.Copy(registry, smallfixes.Builders())
	maps.Copy(registry, secinput.Builders())
	maps.Copy(registry, queryloops.Builders())
	maps.Copy(registry, syncio.Builders())
	maps.Copy(registry, typeorm.Builders())
	maps.Copy(registry, writes.Builders())
	maps.Copy(registry, shapes.Builders())
	maps.Copy(registry, integrity.Builders())
	maps.Copy(registry, frontend.Builders())
	maps.Copy(registry, secexposure.Builders())
	return registry
}

// AllJavaScriptRules is every rule id that has a JavaScript builder in performance/site-fix.ts, ported or not, in
// registry order. A finding of one of these rules that Builders lacks needs the JavaScript builder.
func AllJavaScriptRules() []string {
	return slices.Clone(sitefix.Data().JavaScriptRules)
}
