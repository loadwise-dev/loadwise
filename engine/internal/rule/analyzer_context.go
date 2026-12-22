package rule

// SetAnalyzerContext stores the analyzer's own rule context for this file (PerformanceRuleContext,
// SecurityRuleContext, ...), so that an entry reads the one context its analyzer built instead of building a private
// copy. The analyzer calls it once per file, before the first entry runs.
func (c *Context) SetAnalyzerContext(value any) {
	c.analyzer = value
}

// AnalyzerContext is the value SetAnalyzerContext stored, nil before the analyzer stored one.
func (c *Context) AnalyzerContext() any {
	return c.analyzer
}
