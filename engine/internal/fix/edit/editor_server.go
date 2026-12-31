package edit

// What the language server asks of the same rules when it builds workspace edits (internal/editorserver).

// IsChangeApplied reports whether the rewritten block around row is already in lines.
func IsChangeApplied(lines []string, row int, change Change) bool {
	return isChangeApplied(lines, row, change)
}

// CombineImportAdditions combines two additions to the same unchanged one-line named import.
func CombineImportAdditions(before, first, second string) (string, bool) {
	return combineImportAdditions(before, first, second)
}
