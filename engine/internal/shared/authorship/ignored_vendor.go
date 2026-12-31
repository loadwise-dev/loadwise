package authorship

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const ignoredVendorReason = "This file sits in a vendor folder that the project's lint or format ignore file names and leaves out. Check upstream before editing the copy."

// Unlike vendorRoot, no externals: projects keep the clients of outside services there and ignore them as generated.
var libraryFolderName = regexp.MustCompile(`(?i)^(?:[^\n]*?/)??[_.]*(?:vendors?|vendored|third[-_]?party|3(?:rd[-_]?)?party|bower_components)/`)

// A folder that a site serves to browsers, or that only ever holds other people's code. Elsewhere "vendor" is often what
// the project's own code is about, or code that its company shares between its products.
var servedVendorFolder = regexp.MustCompile(`(?i)(?:^|/)(?:(?:static|public|assets|javascripts|js|scripts)/[_.]*vendors?|[_.]*(?:vendored|third[-_]?party|3(?:rd[-_]?)?party|bower_components))/$`)

// The ignore files of the tools that check a project's own scripts.
var ignoreFiles = []string{".eslintignore", ".prettierignore", ".jshintignore"}

// ignoreEntries are the folders that the ignore files name by their full path, and the literal parts of the patterns
// that take files back.
type ignoreEntries struct {
	folders  []string
	restored []string
}

// inIgnoredVendor recognises the files of a vendor folder that an ignore file names by its path. A pattern of one name,
// such as vendor/, matches a folder of that name anywhere, the project's own code about its vendors included; a full
// path names one folder that the project chose to leave out.
func (copies *Judge) inIgnoredVendor(file, text string) bool {
	vendor := libraryFolderName.FindString(file)
	if !servedVendorFolder.MatchString(vendor) {
		return false
	}
	entries := copies.ignoreEntries()
	if !coversAny(entries.folders, file, vendor) || slices.ContainsFunc(entries.restored, func(part string) bool { return strings.Contains(file, part) }) {
		return false
	}
	for _, holder := range holderNames(attributionHeader(text)) {
		if copies.identity().owns(holder) {
			return false
		}
	}
	return true
}

// coversAny is true when an entry is file or a folder above it, and not a folder above within.
func coversAny(entries []string, file, within string) bool {
	for _, entry := range entries {
		if (file == entry || strings.HasPrefix(file, entry+"/")) && len(entry)+1 >= len(within) {
			return true
		}
	}
	return false
}

func (copies *Judge) ignoreEntries() *ignoreEntries {
	if copies.ignoredEntries != nil {
		return copies.ignoredEntries
	}
	entries := &ignoreEntries{}
	copies.ignoredEntries = entries
	for _, name := range ignoreFiles {
		text := copies.text(name)
		if text == "" {
			continue
		}
		for line := range strings.Lines(text) {
			entries.add(strings.TrimSpace(line))
		}
	}
	return entries
}

func (entries *ignoreEntries) add(line string) {
	if restored, isRestored := strings.CutPrefix(line, "!"); isRestored {
		// Any file whose path holds a literal part of the pattern can be taken back.
		for _, part := range strings.FieldsFunc(restored, isWildcard) {
			if part = strings.Trim(part, "/"); part != "" {
				entries.restored = append(entries.restored, part)
			}
		}
		return
	}
	pattern := line
	for _, suffix := range []string{"/**/*", "/**", "/*", "/"} {
		pattern = strings.TrimSuffix(pattern, suffix)
	}
	// Only a slash before the last name anchors a pattern to the root.
	anchored := strings.Contains(strings.TrimSuffix(line, "/"), "/")
	pattern = strings.TrimPrefix(pattern, "/")
	if !anchored || pattern == "" || strings.HasPrefix(pattern, "#") || strings.IndexFunc(pattern, isWildcard) >= 0 {
		return
	}
	entries.folders = append(entries.folders, pattern)
}

func isWildcard(char rune) bool {
	return strings.ContainsRune("*?[\\", char)
}
