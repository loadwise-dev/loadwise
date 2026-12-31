package servicecallsservice

// SemverValid reports whether `semver.valid(text)` returns a version.
func SemverValid(text string) bool {
	_, valid := parseSemverVersion(text)
	return valid
}

// SemverVersion is `semver.valid(text)`: the canonical version without build metadata.
func SemverVersion(text string) (string, bool) {
	version, valid := parseSemverVersion(text)
	if !valid {
		return "", false
	}
	return version.version, true
}

// SemverCompare is `semver.compare(left, right)`; false when either is not a version, where JavaScript throws.
func SemverCompare(left, right string) (int, bool) {
	first, firstValid := parseSemverVersion(left)
	second, secondValid := parseSemverVersion(right)
	if !firstValid || !secondValid {
		return 0, false
	}
	return first.compare(second), true
}
