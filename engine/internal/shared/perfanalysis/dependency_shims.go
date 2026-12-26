package perfanalysis

func containsString(values []string, value string) bool {
	for _, candidate := range values {
		if candidate == value {
			return true
		}
	}
	return false
}

func isAbsolutePath(path string) bool {
	return len(path) > 0 && path[0] == '/' || (len(path) > 1 && path[1] == ':')
}
