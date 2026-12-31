// Containment of one path in another. Kept in step with lib/shared/system/path-inside.ts, which the Node API and the
// GitHub Action use.
package system

import "strings"

// IsParentRelative reports whether a normalized path starts with a parent segment
// using either Windows or POSIX separators. Names such as "..config" are ordinary files.
func IsParentRelative(relative string) bool {
	return relative == ".." || strings.HasPrefix(relative, "../") || strings.HasPrefix(relative, `..\`)
}

// Lexical path containment. `path.relative` resolves both paths first, so trailing separators and `.`
// segments do not matter, Windows drive letters compare case-insensitively, a sibling such as `/a/bc`
// comes out as `../bc` rather than matching the `/a/b` prefix, and a path on another Windows drive comes
// out absolute. None of this follows symbolic links; callers that need that pass real paths.

// relativeInside returns the path of `child` below `parent`; ok is false (`undefined`) when it escapes.
func relativeInside(parent string, child string, pathFlavor []PathFlavor) (string, bool) {
	flavor := flavorOf(pathFlavor)
	relative := flavor.Relative(parent, child)
	escapes := relative == ".." || strings.HasPrefix(relative, ".."+flavor.Sep) || flavor.IsAbsolute(relative)
	if escapes {
		return "", false
	}
	return relative, true
}

// IsPathInside reports whether `child` lies strictly below `parent`; the same path is not inside itself.
func IsPathInside(parent string, child string, pathFlavor ...PathFlavor) bool {
	relative, inside := relativeInside(parent, child, pathFlavor)
	return inside && relative != ""
}

// IsPathInsideOrEqual reports whether `child` is `parent` itself or lies below it.
func IsPathInsideOrEqual(parent string, child string, pathFlavor ...PathFlavor) bool {
	_, inside := relativeInside(parent, child, pathFlavor)
	return inside
}
