package lwconfig

// ParameterLimit is the polyglot scan's parameterLimit of lib/maintainability/engine-scan.ts:
// (limitsFor?.(file) ?? policy.limits).longParameterCount.
func ParameterLimit(settings *Settings, root string) (func(file string) float64, error) {
	parsed, err := PolicyFromConfig(settings.Maintainability)
	if err != nil {
		return nil, err
	}
	limits := parsed.Limits
	if settings.Filename == "" {
		value, _ := get(limits, "longParameterCount").(float64)
		return func(string) float64 { return value }, nil
	}
	return func(file string) float64 {
		value, _ := get(configuredLimits(settings, root, limits, file), "longParameterCount").(float64)
		return value
	}, nil
}
