package workspace

// The markup questions the language server asks about a folder's files (internal/editorserver).

// IsMarkupFile reports whether the checks read the file as markup.
func IsMarkupFile(file string) bool { return isMarkupFile(file) }

// IsPerfMarkupFile is true for Vue and Svelte components, any index.html and SvelteKit's src/app.html.
func IsPerfMarkupFile(file string) bool { return isPerfMarkupFile(file) }
