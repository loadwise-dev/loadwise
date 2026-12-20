package rule

// Finding is one finding as the analyzer hands it to the scan: an ordered object whose keys follow the order the
// TypeScript rule assigns them in. The conventional first five are file, line, column, ruleId and message.
type Finding struct {
	Object
	// Plans holds the fix plans the TypeScript engine keeps under symbol keys (errorCausePlan, throwStringPlan). They
	// travel beside the finding, as lib/performance/parallel/finding-plans.ts carries them between threads.
	Plans *Object
	// Claim is the key a rule claimed with Program.Claim to report this finding; nil for a finding every file reports.
	Claim any
}

// NewFinding builds `{ file, line, column, ruleId, message }` in that key order. Line and column are one-based.
func NewFinding(file string, line int, column int, ruleID string, message string) *Finding {
	finding := &Finding{Object: *NewObject()}
	finding.Set("file", file).Set("line", line).Set("column", column).Set("ruleId", ruleID).Set("message", message)
	return finding
}

// EmptyFinding is `{}`, for rules that assign the keys in another order.
func EmptyFinding() *Finding {
	return &Finding{Object: *NewObject()}
}

func (f *Finding) RuleID() string { return f.String("ruleId") }
func (f *Finding) File() string   { return f.String("file") }
func (f *Finding) Line() int      { return f.Int("line") }
func (f *Finding) Column() int    { return f.Int("column") }

// SetPlan attaches a fix plan under the name finding-plans.ts gives it ("errorCause" or "throwString").
func (f *Finding) SetPlan(name string, plan any) {
	if f.Plans == nil {
		f.Plans = NewObject()
	}
	f.Plans.Set(name, plan)
}

// Set is Object.Set, returning the finding so that calls chain while a rule builds it.
func (f *Finding) Set(key string, value any) *Finding {
	f.Object.Set(key, value)
	return f
}

// SetIf is Object.SetIf, returning the finding.
func (f *Finding) SetIf(condition bool, key string, value any) *Finding {
	f.Object.SetIf(condition, key, value)
	return f
}

// MarshalJSON keeps the finding's own undefined keys as markers, so that Node restores them in place. Nested objects
// drop theirs, as JSON.stringify does.
func (f *Finding) MarshalJSON() ([]byte, error) {
	return f.Object.marshal(true)
}
