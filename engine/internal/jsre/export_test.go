package jsre

import "sync"

func init() {
	compiledPatterns = &sync.Map{}
}

// FilterVerdict exposes the prefilter to the external differential test: ok is false when the pattern has none.
func (r *Regexp) FilterVerdict(text string) (possible bool, decided bool, ok bool) {
	if !r.possibleAtStart(text) {
		return false, true, true
	}
	if r.literals().filter == nil {
		return true, false, r.literals().head != nil
	}
	possible, decided = r.literals().filter.verdict(text)
	return possible, decided, true
}

// TestWithoutFilter is Test on the regexp2 engine alone.
func (r *Regexp) TestWithoutFilter(text string) bool {
	return r.testWithoutFilter(text)
}

// Invalid is MustCompile for a pattern that CompiledPatterns must not list.
func Invalid(pattern string) *Regexp { return newRegexp(pattern, "") }

// CompileError compiles both programs of the pattern and returns what is wrong with it.
func (r *Regexp) CompileError() error {
	if _, err := r.compiled(false); err != nil {
		return err
	}
	_, err := r.compiled(r.hasBoundaries)
	return err
}

// CompiledPatterns lists every MustCompile pattern by "flags/pattern".
func CompiledPatterns() map[string]*Regexp {
	patterns := map[string]*Regexp{}
	compiledPatterns.Range(func(key, value any) bool {
		patterns[key.(string)] = value.(*Regexp)
		return true
	})
	return patterns
}
