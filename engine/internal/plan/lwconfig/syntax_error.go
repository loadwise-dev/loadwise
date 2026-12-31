package lwconfig

// JSONSyntaxError is the SyntaxError `JSON.parse(text)` throws; nil when the text parses.
func JSONSyntaxError(text string) error {
	_, err := parseJSON(text)
	return err
}
