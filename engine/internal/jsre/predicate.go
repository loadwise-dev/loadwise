package jsre

// Predicate is a pattern a caller only tests, whose TypeScript text takes quadratic time on a long text that does not
// match. Long texts are tested with a rewrite that answers alike in linear time; it is slower per character, so short
// ones keep the original. There is no Exec or All: the rewrite need not find the same match.
type Predicate struct {
	original, linear *Regexp
}

// longestQuadraticText bounds the original to well under a second on the worst text.
const longestQuadraticText = 8 << 10

// MustCompilePredicate compiles the TypeScript pattern and its linear rewrite.
func MustCompilePredicate(original string, linear string, flags string) *Predicate {
	return &Predicate{original: MustCompile(original, flags), linear: MustCompile(linear, flags)}
}

// Test is `original.test(text)`.
func (p *Predicate) Test(text string) bool {
	if len(text) > longestQuadraticText {
		return p.linear.Test(text)
	}
	return p.original.Test(text)
}
