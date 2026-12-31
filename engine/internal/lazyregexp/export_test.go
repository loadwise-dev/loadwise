package lazyregexp

import "sync"

func init() {
	patterns = &sync.Map{}
}

// Patterns lists every pattern given to MustCompile.
func Patterns() map[string]*Regexp {
	known := map[string]*Regexp{}
	patterns.Range(func(key, value any) bool {
		known[key.(string)] = value.(*Regexp)
		return true
	})
	return known
}

// Invalid is MustCompile for a pattern that Patterns must not list.
func Invalid(pattern string) *Regexp { return &Regexp{source: pattern} }
