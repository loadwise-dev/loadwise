package checkrun

// IsExpectedFailure reports whether a check's failure message is a mistake in what was asked, not a fault of Loadwise.
func IsExpectedFailure(message string) bool { return isExpectedCheckerError(message) }

// NodeTemporaryDirectory is os.tmpdir() of Node, which reads TEMP before TMP on Windows.
func NodeTemporaryDirectory(getenv func(string) string) string { return nodeTemporaryDirectory(getenv) }
