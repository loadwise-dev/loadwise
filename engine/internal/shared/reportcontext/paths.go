package reportcontext

import (
	"strings"
)

// normalizeSlashes is normalizeSlashes of lib/shared/system/posix-path.ts.
func normalizeSlashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

// baseName is path.basename.
func baseName(file string) string {
	return file[strings.LastIndexByte(file, '/')+1:]
}
