// Port of lib/maintainability/types/finding-comparison.ts.
package model

// ComparisonLanguage is the language of a before/after rewrite.
type ComparisonLanguage string

const (
	ComparisonLanguageJavaScript ComparisonLanguage = "javascript"
	ComparisonLanguageTypeScript ComparisonLanguage = "typescript"
)

// FindingComparison is a before/after rewrite shown with a finding to explain a suggested restructuring.
type FindingComparison struct {
	Line     int
	Before   string
	Code     string
	Inline   string
	Note     string
	Language ComparisonLanguage
}
