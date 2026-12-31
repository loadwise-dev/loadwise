package system

// IgnoredFolderName reports a folder name that never holds the project's own sources (ignoredFolders of
// build-output.ts).
func IgnoredFolderName(name string) bool { return ignoredFolders[name] }
