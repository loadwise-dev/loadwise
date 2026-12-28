package reportcontext

import "testing"

func TestDemonstrationReason(t *testing.T) {
	for file, demonstrates := range map[string]bool{
		"src/ui/badge.stories.tsx":                        true,
		"src/ui/badge.example.jsx":                        true,
		"src/ui/badge.tsx":                                false,
		"src/stories/reader.tsx":                          false,
		"player/embed-tests/index.html":                   true,
		`player\\test\\index.html`:                        true,
		"player/test_files/index.html":                    true,
		"src/app/tests/[id]/page.tsx":                     false,
		"src/pages/speed-test/index.tsx":                  false,
		"app/products/specs/page.tsx":                     false,
		"speed-test/index.html":                           false,
		"app/src/test/resources/a.html":                   true,
		"src/tests/reader.html":                           true,
		"docs/testing/index.html":                         false,
		"src/latest/index.html":                           false,
		"src/contest/index.html":                          false,
		"docs/mockups/checkout.html":                      true,
		"docs/design/2024/checkout.html":                  true,
		"docs/plans/checkout.html":                        true,
		"docs/design/checkout.tsx":                        false,
		"docs/guide/checkout.html":                        false,
		"app/pages/plans/checkout.html":                   false,
		"app/checkout-mock.html":                          true,
		"app/hammock.html":                                false,
		"src/components/fixtures/FixtureCard.tsx":         false,
		"src/components/test/QuestionForm.tsx":            false,
		"src/components/specs/SpecTable.tsx":              false,
		"packages/web/widgets/quiz/test/Question.vue":     false,
		"src/components/test/QuestionForm.test.tsx":       true,
		"src/components/fixtures/FixtureCard.fixture.tsx": true,
		"src/components/fixtures/fixtures.ts":             true,
		"src/components/button/test/button.e2e.ts":        true,
		"src/components/button/test/basic/index.html":     true,
		"src/components/tests/Button.tsx":                 true,
		"src/components/__tests__/Button.tsx":             true,
		"test/components/Button.tsx":                      true,
		"src/test/fixtures/Page.tsx":                      true,
		"cypress/fixtures/page.html":                      true,
		"":                                                false,
	} {
		if got := DemonstrationReason(file) != ""; got != demonstrates {
			t.Errorf("%q: got %v, want %v", file, got, demonstrates)
		}
	}
}
