package reportcontext

import regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"

var (
	storyFile = regexp.MustCompile(`(?i)\.(?:stories|story|examples?)(?:\.[\w-]+)*$`)

	// Names such as `embed-tests` and `test_files`. A speed test or a blood test can be a product.
	testPageDirectory = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|specs?|__tests?__|__testonly__|fixtures?|(?:embed|e2e|integration|unit|smoke|site|browser|visual|regression|performance|manual|ui|component|system|functional|acceptance|playwright|cypress)[-_]tests?|tests?[-_](?:files?|resources?|data|assets|pages?|cases?|apps?|sites?|fixtures?|support))/`)
	// Below these folders a name is part of an address or a feature, as in app/tests/[id]/page.tsx.
	// Below a component folder only `fixtures`, `test` and `specs` are also product words: sports fixtures, a quiz, product
	// specifications. Other names there, such as `tests`, keep meaning tests.
	screenDirectory = regexp.MustCompile(`(?i)(?:^|/)(?:(?:app|pages|routes|views|screens|features|modules)/(?:[^/]+/)*|(?:components|ui|widgets|sections|layouts|containers|blocks)/(?:[^/]+/)*(?:fixtures|test|specs)/)$`)
	// A file named as a test stays one in such a folder, and so does the index.html that web component tests open.
	testFileName = regexp.MustCompile(`(?i)(?:(?:[._-](?:test|spec)|\.(?:e2e|cy|fixtures?))\.[cm]?[jt]sx?|(?:^|/)(?:fixtures?\.[cm]?[jt]sx?|index\.html?))$`)
	sourceTests  = regexp.MustCompile(`(?i)(?:^|/)(?:src/tests?|__tests?__|__testonly__)/`)
	mockupPage   = regexp.MustCompile(`(?i)(?:^|/)(?:(?:[\w-]+[-_])?(?:mock-?ups?|prototypes?|wireframes?)/|docs?/(?:[^/]+/)*(?:designs?|plans?)/).*\.html?$|(?:^|[/_-])(?:mock-?up|mock|wireframe)\.html?$`)
)

// DemonstrationReason says why a file shows or tests markup instead of serving people, or "". The path is relative to
// the scanned folder, so a page of a test application counts even when that application is a package of its own.
func DemonstrationReason(file string) string {
	file = normalizeSlashes(file)
	switch {
	case storyFile.MatchString(file):
		return "This file demonstrates a component in a component gallery; it is not a screen of the product."
	case inTestFolder(file):
		return "This file is in a test folder. Check whether anyone but the tests opens it."
	case mockupPage.MatchString(file):
		return "This page is a design mock-up or a plan. Check whether it is also served to users."
	}
	return ""
}

func inTestFolder(file string) bool {
	folder := testPageDirectory.FindStringIndex(file)
	if folder == nil {
		return false
	}
	productFolder := screenDirectory.MatchString(file[:folder[1]]) && !testFileName.MatchString(file)
	return !productFolder || sourceTests.MatchString(file)
}
