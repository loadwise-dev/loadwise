package analysismodule

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

// Node's `path` module as the engine needs it. The engine keeps every path with forward slashes, so the platform
// functions (platformJoin, platformResolve, ...) take and return `/` paths where Node on Windows would return
// backslashes, and understand a drive root such as `C:/`. The posix functions are `path.posix` exactly, so `C:/x` is
// an ordinary relative path to them. Ported from Node's lib/path.js. A relative input to platformResolve stays relative:
// the callers pass absolute roots.

// rootOf splits a slash path into its root (including a UNC share) and the rest.
func rootOf(text string) (string, string) {
	if strings.HasPrefix(text, "//") {
		root := nodepath.Win32.Root(text)
		return root, text[len(root):]
	}
	if strings.HasPrefix(text, "/") {
		return "/", text[1:]
	}
	if len(text) >= 3 && text[1] == ':' && text[2] == '/' &&
		((text[0] >= 'a' && text[0] <= 'z') || (text[0] >= 'A' && text[0] <= 'Z')) {
		return text[:3], text[3:]
	}
	return "", text
}

func withForwardSlashes(text string) string {
	return strings.ReplaceAll(text, "\\", "/")
}

// platformIsAbsolute is path.isAbsolute.
func platformIsAbsolute(text string) bool {
	root, _ := rootOf(withForwardSlashes(text))
	return root != ""
}

// isNormal is a quick test that a path is as platformNormalize writes it. Nearly every path of a scan passes.
func isNormal(text string) bool {
	return text != "" && text[0] != '.' && !strings.HasSuffix(text, "/") &&
		strings.IndexByte(text, '\\') < 0 && !strings.Contains(text, "//") && !strings.Contains(text, "/.")
}

// platformNormalize is path.normalize.
func platformNormalize(text string) string {
	if isNormal(text) {
		return text
	}
	text = withForwardSlashes(text)
	if text == "" {
		return "."
	}
	root, rest := rootOf(text)
	trailing := strings.HasSuffix(rest, "/")
	normalized := nodepath.NormalizeSegments(rest, root == "")
	if normalized == "" && root == "" {
		if trailing {
			return "./"
		}
		return "."
	}
	if trailing && normalized != "" {
		normalized += "/"
	}
	return root + normalized
}

// platformJoin is path.join.
func platformJoin(parts ...string) string {
	joined := ""
	for _, part := range parts {
		if part == "" {
			continue
		}
		if joined == "" {
			joined = part
		} else {
			joined = strings.TrimSuffix(joined, "/") + "/" + part
		}
	}
	if joined == "" {
		return "."
	}
	return platformNormalize(joined)
}

// platformResolve is path.resolve for the arguments the callers pass: the right-most absolute argument starts the
// path, and a path with no absolute argument stays relative.
func platformResolve(parts ...string) string {
	resolved := ""
	for index := len(parts) - 1; index >= 0; index-- {
		part := withForwardSlashes(parts[index])
		if part == "" {
			continue
		}
		if resolved == "" {
			resolved = part
		} else {
			resolved = strings.TrimSuffix(part, "/") + "/" + resolved
		}
		if platformIsAbsolute(part) {
			break
		}
	}
	if resolved == "" {
		return "."
	}
	normalized := platformNormalize(resolved)
	root, _ := rootOf(normalized)
	if len(normalized) > len(root) && strings.HasSuffix(normalized, "/") {
		normalized = normalized[:len(normalized)-1]
	}
	return normalized
}

// platformDirname is path.dirname.
func platformDirname(text string) string {
	text = withForwardSlashes(text)
	root, rest := rootOf(text)
	if rest == "" {
		if root == "" {
			return "."
		}
		return root
	}
	parent := nodepath.Posix.Dirname(rest)
	if parent == "." {
		if root == "" {
			return "."
		}
		return strings.TrimSuffix(root, "/") + "/"
	}
	return root + strings.TrimPrefix(parent, "/")
}

// platformBasename is path.basename(text).
func platformBasename(text string) string {
	return nodepath.Posix.Basename(withForwardSlashes(text))
}

// platformRelative is path.relative.
func platformRelative(from string, to string) string {
	from = platformResolve(from)
	to = platformResolve(to)
	if from == to {
		return ""
	}
	fromRoot, fromRest := rootOf(from)
	toRoot, toRest := rootOf(to)
	if !strings.EqualFold(fromRoot, toRoot) {
		return to
	}
	fromParts := splitSegments(fromRest)
	toParts := splitSegments(toRest)
	shared := 0
	for shared < len(fromParts) && shared < len(toParts) && fromParts[shared] == toParts[shared] {
		shared++
	}
	segments := []string{}
	for range fromParts[shared:] {
		segments = append(segments, "..")
	}
	segments = append(segments, toParts[shared:]...)
	return strings.Join(segments, "/")
}

func splitSegments(text string) []string {
	segments := []string{}
	for segment := range strings.SplitSeq(text, "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	return segments
}
