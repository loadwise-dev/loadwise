package analysis

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	upstreamReleaseReason = "The banner gives this file's library a release number, its own upstream address and the copyright of authors that this project's licences and manifests do not name. Check upstream before editing the copy."
	umdLibraryReason      = "This file in a library folder is one wrapper that publishes the library named like the file to AMD, CommonJS and browser globals, as a distributed library does. Check upstream before editing the copy."
)

var (
	// "@license countdown.js v2.6.1 http://countdownjs.org": the address on the title line belongs to the release.
	titleRelease = regexp.MustCompile(`(?i)^(?:@license\s+)?([\w$][\w.$-]*?)(?:\.js)?\s+v?\d+\.\d+[\w.-]*\s+(?:-\s+)?https?://([^\s/]+)(/\S*)?`)
	versionField = regexp.MustCompile(`(?im)^[ \t*/!#]*@?version\s*:?\s*v?\d+\.\d+`)
	namedVersion = regexp.MustCompile(`(?i)([\w$][\w.$-]*?)(?:\.js)?[\s,:-]+(?:version\s+)?v?\d+\.\d+`)
	repository   = regexp.MustCompile(`https?://(?:www\.)?(?:github\.com|gitlab\.com|bitbucket\.org)/([\w.-]+)/([\w.-]+)`)
	globalExport = regexp.MustCompile(`\b(?:window|self|root|global|globalThis|this)\.([A-Za-z_$][\w$]*)\s*=`)
	// A file named after a library and more, such as select2-checkout.js, can be the project's own code built on the
	// library, so its banner has to call it a changed copy of the original.
	changedCopy = regexp.MustCompile(`(?i)\b(?:patched|modified|forked|original)\b`)
)

// releaseNames are the names a copied library file carries: "select2-patched.js" is still Select2.
func releaseNames(file string) []string {
	names := []string{}
	if full := libraryName(file); len(full) >= minProjectName {
		names = append(names, full)
	}
	stem := strings.TrimSuffix(path.Base(file), path.Ext(file))
	segments := strings.FieldsFunc(stem, func(char rune) bool { return char == '-' || char == '_' || char == '.' })
	if len(segments) == 0 {
		return names
	}
	if first := plainName(segments[0]); len(first) >= minProjectName && !slices.Contains(names, first) {
		names = append(names, first)
	}
	return names
}

// releasedOnTitle accepts a title line that names the file, its release and an address naming the library.
func (owner *projectOwner) releasedOnTitle(notice string, names []string) bool {
	title, _, _ := strings.Cut(strings.TrimLeft(notice, "/*! \t\r\n"), "\n")
	release := titleRelease.FindStringSubmatch(title)
	if release == nil || !slices.Contains(names, plainName(release[1])) {
		return false
	}
	page := plainName(release[2] + release[3])
	return strings.Contains(page, plainName(release[1])) && !sourceView.MatchString(release[3]) && !owner.publishes(page)
}

// releasedFromRepository accepts a link to the library's own repository together with a release number.
func (owner *projectOwner) releasedFromRepository(notice string, names []string, fullName string) bool {
	linked := slices.ContainsFunc(repository.FindAllStringSubmatch(notice, -1), func(link []string) bool {
		library := plainName(strings.TrimSuffix(link[2], ".git"))
		namesCopy := library == fullName || changedCopy.MatchString(notice)
		return slices.Contains(names, library) && namesCopy && !owner.publishes(plainName(link[1]+link[2]))
	})
	return linked && hasRelease(notice, names)
}

// hasRelease ignores the version of a licence such as "Apache License, Version 2.0", which can wrap onto its own line.
func hasRelease(notice string, names []string) bool {
	for _, bounds := range versionField.FindAllStringIndex(notice, -1) {
		line, _, _ := strings.Cut(notice[bounds[0]:], "\n")
		before := strings.TrimRight(notice[:bounds[0]], " \t\r\n*/#")
		previous := before[strings.LastIndex(before, "\n")+1:]
		if !strings.Contains(strings.ToLower(previous+line), "licen") {
			return true
		}
	}
	return slices.ContainsFunc(namedVersion.FindAllStringSubmatch(notice, -1), func(release []string) bool {
		return slices.Contains(names, plainName(release[1]))
	})
}

func upstreamReleaseNotice(notices []string, names []string, fullName string, owner *projectOwner) bool {
	return slices.ContainsFunc(notices, func(notice string) bool {
		return owner.releasedOnTitle(notice, names) || owner.releasedFromRepository(notice, names, fullName)
	})
}

// A banner can also describe a file of the project's own library, so it must name a holder that the project's licences
// and manifests do not name, and an address of the library that is not the project's.
func upstreamReleaseReasonOf(files vfs.FS, source *ast.SourceFile, root, file string) string {
	names := releaseNames(file)
	if files == nil || root == "" || len(names) == 0 {
		return ""
	}
	notices := slices.DeleteFunc(openingNotices(source), func(notice string) bool {
		return !openLicence.MatchString(notice) || !namesHolder(notice) || projectLicence.MatchString(notice)
	})
	if len(notices) == 0 {
		return ""
	}
	joined := strings.Join(notices, "\n")
	owner := readProjectOwner(files, root, file)
	if owner.incomplete || owner.isNamedIn(joined) || owner.sharesRights(joined) || !upstreamReleaseNotice(notices, names, libraryName(file), &owner) {
		return ""
	}
	return upstreamReleaseReason
}

// umdLibrary recognises one wrapper that exports the library named like the file to every module system. An
// application's own module needs one of them, and a second statement can be a local extension.
func umdLibrary(source *ast.SourceFile, file string) bool {
	if !libraryFolder.MatchString(file) || !javaScriptName.Test(file) || !singleScriptExpression(source) {
		return false
	}
	text := source.Text()
	if !strings.Contains(text, "define.amd") || !strings.Contains(text, "module.exports") {
		return false
	}
	names := releaseNames(file)
	return slices.ContainsFunc(globalExport.FindAllStringSubmatch(text, -1), func(export []string) bool {
		return slices.Contains(names, plainName(export[1]))
	})
}

// mayOwnLibrary is true when the project's manifests or licences name the library, or could not be read: the wrapper
// can then be the project's own release.
func mayOwnLibrary(files vfs.FS, root, file string) bool {
	if files == nil || root == "" {
		return true
	}
	owner := readProjectOwner(files, root, file)
	return owner.incomplete || slices.ContainsFunc(releaseNames(file), func(name string) bool {
		return slices.Contains(owner.names, name) || owner.words[name]
	})
}

func contextualizeUpstreamRelease(files vfs.FS, source *ast.SourceFile, root, file string, findings []*rule.Finding) {
	isOpen := func(finding *rule.Finding) bool { return finding.String("contextualReason") == "" }
	if !slices.ContainsFunc(findings, isOpen) {
		return
	}
	reason := ""
	if umdLibrary(source, file) && !mayOwnLibrary(files, root, file) {
		reason = umdLibraryReason
	} else {
		reason = upstreamReleaseReasonOf(files, source, root, file)
	}
	if reason == "" {
		return
	}
	for index, finding := range findings {
		if isOpen(finding) {
			findings[index] = withModuleReason(finding, reason)
		}
	}
}
