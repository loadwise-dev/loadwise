package sharedmisc

import (
	"slices"
	"strings"
)

// Discovery accepts module-prefixed JSX and TSX names, but the compiler has no
// script kind for them. Preserve the original inventory for other checkers.
func SupportedScripts(files []string, skip func(file, reason string)) []string {
	var supported []string
	for index, file := range files {
		const suffixLength = len(".cjsx")
		if len(file) >= suffixLength && file[len(file)-suffixLength] == '.' {
			extension := strings.ToLower(file[len(file)-suffixLength:])
			switch extension {
			case ".cjsx", ".mjsx", ".ctsx", ".mtsx":
				if supported == nil {
					supported = slices.Clone(files[:index])
				}
				skip(file, "Unsupported script extension "+extension)
				continue
			}
		}
		if supported != nil {
			supported = append(supported, file)
		}
	}
	if supported == nil {
		return files
	}
	return supported
}
