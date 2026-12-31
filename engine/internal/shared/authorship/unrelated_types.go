package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var (
	javaPackage  = regexp.MustCompile(`(?m)^package\s+([\w.]+)\s*;`)
	javaImport   = regexp.MustCompile(`(?m)^import\s+((?:\w+\.)+)([A-Z]\w*)\s*;`)
	javaTypeName = regexp.MustCompile(`(?:^|[^.\w"])([A-Z]\w*)\b`)
	// StringUtils.trim(name) calls a helper, whichever library has it. The function does not work on such a type.
	staticCall  = regexp.MustCompile(`^\s*\.\s*\w+\s*\(`)
	javaLiteral = regexp.MustCompile(`"(?:[^"\\\n]|\\.)*"|//[^\n]*`)
	// An annotation such as @Nullable does not change which values a function accepts.
	javaAnnotation = regexp.MustCompile(`@[\w.]+(?:\s*\((?:[^()]|\([^()]*\))*\))?`)
)

// The common types of java.lang and java.util. A shared function can take the wider of two, such as a Collection. Others
// stay apart: an IntConsumer is no DoubleConsumer.
var platformTypes = wordSet("Object String CharSequence StringBuilder StringBuffer Number Byte Short Integer Long Float Double Boolean Character Void " +
	"Class Enum Record Iterable Comparable Runnable Thread Throwable Exception RuntimeException Error AutoCloseable " +
	"Collection List ArrayList LinkedList Set HashSet LinkedHashSet SortedSet NavigableSet TreeSet EnumSet Map HashMap LinkedHashMap SortedMap NavigableMap TreeMap EnumMap " +
	"Queue Deque ArrayDeque PriorityQueue Vector Stack Hashtable Properties Iterator ListIterator Enumeration Comparator Optional " +
	"Date Calendar Locale TimeZone Currency UUID Random Scanner BitSet")

// usesUnrelatedTypes tells whether no two of the places work on the same types. Java compares the names of types, so a
// function for one of them does not accept another of the same shape. Overloads in one file are the project's own choice.
func (copies *Judge) usesUnrelatedTypes(sites []site) bool {
	if slices.ContainsFunc(sites, func(place site) bool { return path.Ext(place.file) != ".java" }) {
		return false
	}
	uses := make([]typeUse, len(sites))
	for index, place := range sites {
		text := copies.recentText(place.file)
		function := comparableCode(functionText(text, place.line))
		if function == "" {
			return false
		}
		own := strings.TrimSuffix(path.Base(place.file), ".java")
		names := slices.DeleteFunc(typeNames(function), func(name string) bool { return name == own })
		uses[index] = typeUse{file: place.file, parameters: parameterTypes(function, importedTypes(text)), origins: copies.typeOrigins(place.file, names)}
	}
	for index, first := range uses {
		for _, second := range uses[index+1:] {
			if first.file == second.file || !first.takesOtherTypes(second) && !differ(first.origins, second.origins) {
				return false
			}
		}
	}
	return true
}

// typeUse is what one copy says about its types.
type typeUse struct {
	file string
	// The names of the project's types in the parameter list, as one text.
	parameters string
	origins    map[string]string
}

// takesOtherTypes needs a type on both sides: a copy without parameters reads the same value from a field.
func (use typeUse) takesOtherTypes(other typeUse) bool {
	return use.parameters != "" && other.parameters != "" && use.parameters != other.parameters
}

var (
	parameterList = regexp.MustCompile(`\w\s*\(((?:[^(){]|\([^(){]*\))*)\)[^(){]*\{`)
	// One letter names a type parameter, which stands for any type.
	namedType = regexp.MustCompile(`\b[A-Z]\w+(?:\.\w+)*`)
)

// comparableCode leaves the text that the compiler reads as types and statements.
func comparableCode(function string) string {
	return javaAnnotation.ReplaceAllString(javaLiteral.ReplaceAllString(function, ""), "")
}

func parameterTypes(function string, imported map[string]string) string {
	list := parameterList.FindStringSubmatch(function)
	if list == nil {
		return ""
	}
	names := slices.DeleteFunc(namedType.FindAllString(list[1], -1), func(name string) bool {
		outer, _, _ := strings.Cut(name, ".")
		// One function that takes an Exception accepts both.
		return isPlatformType(outer, imported) || strings.HasSuffix(outer, "Exception") || strings.HasSuffix(outer, "Error")
	})
	return strings.Join(names, " ")
}

func isPlatformType(name string, imported map[string]string) bool {
	origin := imported[name]
	return platformTypes[name] && (origin == "" || strings.HasPrefix(origin, "java."))
}

// differ needs both origins: a wildcard import, a nested type or a common type of the platform leaves one unknown, and proves nothing.
func differ(first, second map[string]string) bool {
	for name, origin := range first {
		if other := second[name]; other != "" && other != origin {
			return true
		}
	}
	return false
}

// typeNames leaves out a name that only calls static methods.
func typeNames(code string) []string {
	names := []string{}
	for _, match := range javaTypeName.FindAllStringSubmatchIndex(code, -1) {
		if !staticCall.MatchString(code[match[3]:]) {
			names = append(names, code[match[2]:match[3]])
		}
	}
	return names
}

// typeOrigins maps each name to the package that file takes it from. Names that neither an import nor a file of the same
// package explains are left out, and so are the common types of the platform.
func (copies *Judge) typeOrigins(file string, names []string) map[string]string {
	text := copies.recentText(file)
	imported := importedTypes(text)
	own := ""
	if declared := javaPackage.FindStringSubmatch(text); declared != nil {
		own = declared[1] + "."
	}
	origins := make(map[string]string)
	for _, name := range names {
		if origin := imported[name]; origin != "" {
			if !isPlatformType(name, imported) {
				origins[name] = origin
			}
		} else if copies.holdsOne(path.Dir(file), []string{name + ".java"}) {
			origins[name] = own
		}
	}
	return origins
}

func importedTypes(text string) map[string]string {
	imported := make(map[string]string)
	for _, match := range javaImport.FindAllStringSubmatch(text, -1) {
		imported[match[2]] = match[1]
	}
	return imported
}

const signatureLines = 6

// functionText returns the function at line with its signature. A finding can name the first line of the body.
func functionText(text string, line int) string {
	lines := strings.Split(text, "\n")
	if line < 1 || line > len(lines) {
		return ""
	}
	start := line - 1
	for start > 0 && line-1-start < signatureLines && !endsStatement(lines[start-1]) {
		start--
	}
	depth, opened := 0, false
	for end := start; end < len(lines); end++ {
		depth += strings.Count(lines[end], "{") - strings.Count(lines[end], "}")
		opened = opened || strings.Contains(lines[end], "{")
		if opened && depth <= 0 {
			return strings.Join(lines[start:end+1], "\n")
		}
	}
	return ""
}

func endsStatement(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasSuffix(trimmed, ";") || strings.HasSuffix(trimmed, "}") || strings.HasSuffix(trimmed, "*/") ||
		strings.HasSuffix(trimmed, "{") && !strings.Contains(trimmed, "(")
}
