package syntaxops

// ImportedCall is a call whose callee one of the file's imports names.
type ImportedCall = importedCall

// ImportedCalls is the importedCalls operation in this process: for each line, the calls on it and those building the
// local variables it reads, whose callee is imported.
func ImportedCalls(file, text string, lines []int) (calls [][]ImportedCall, err error) {
	defer contained("importedCalls", &err)
	result, err := importedCalls(importedCallsInput{File: file, Text: text, Lines: lines})
	if err != nil {
		return nil, err
	}
	return result.(map[string]any)["calls"].([][]importedCall), nil
}
