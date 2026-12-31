package authorship

import (
	"encoding/json"
	"net"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
)

const (
	installedReason  = "A package manager installs this folder. Check upstream before editing the copy."
	releaseReason    = "The folder or file name carries the release number of a library. Check upstream before editing the copy."
	thirdPartyReason = "This file sits in a folder for third-party code and uses nothing of this project. Check upstream before editing the copy."
	manifestReason   = "The manifest in this folder names another project's package and repository. Check upstream before editing the copy."
	holderReason     = "This folder is named after another project, whose notice its files carry. Check upstream before editing the copy."
	mainReason       = "The main file of this folder is another project's library. Check upstream before editing the copy."
	importReason     = "This Go package declares the import path of another module. Check upstream before editing the copy."
	packageReason    = "This file is a copy of a package in the project's dependencies. Update the package instead."
	snapshotReason   = "Docusaurus copied this file from the current documentation when it released that version. Change the current documentation first."
)

var (
	installFolders = wordSet("bower_components jspm_packages node_modules")
	// The words say that somebody else wrote the code, although some projects keep their own integrations here.
	thirdPartyFolder = regexp.MustCompile(`(?i)^[_.]*(?:third[-_]?party|3(?:rd[-_]?)?party|vendored)[_.]*$|^_vendor$`)
	// name-1.9.4, name@2.0.1, name_v1.2.3-min
	releasedName = regexp.MustCompile(`(?i)^([a-z][\w.-]*?)[-_@.]v?(\d+(?:\.\d+)+)(?:[-_.]?(?:alpha|beta|rc|src|source|dist|min|custom|release|stable|final|all|full|debug|packed|pack|build|bundle|umd|esm|module)[\w.]*)*$`)
	bareRelease  = regexp.MustCompile(`^v?\d+\.\d+(?:\.\d+)+$`)
	// statement-2024.01.15 is named after a day.
	namedDay = regexp.MustCompile(`^(?:19|20)\d\d\.\d{1,2}\.\d{1,2}(?:\.\d+)*$`)
	// Numbers in these folders count fixtures, steps or releases of the project itself.
	ownVersionFolder = regexp.MustCompile(`(?i)(?:^|/)(?:tests?|__\w+__|specs?|e2e|fixtures?|examples?|samples?|templates?|migrations?|upgrades?|updates?|releases?|changelogs?|docs?|versions?)/`)
	// A folder of numbered steps or of this project's own releases, not of a library.
	ownRelease = wordSet("version versions release releases v ver upgrade update migrate migration migrations schema patch changelog api " +
		"notes snapshot compat node nodejs python php java ruby go golang postgres postgresql mysql mongo mongodb redis gpt claude gemini llama " +
		"example sample demo test level step chapter section page layout file part")
)

// copiedFolder returns why file belongs to a library that somebody else maintains, or "". The evidence is about whole
// folders, so it covers the files of a library that carry no notice.
func (copies *Judge) copiedFolder(file, text string) string {
	reason := copies.folderReason(path.Dir(file))
	if reason == installedReason || reason == snapshotReason {
		return reason
	}
	if reason == "" && copies.carriesDocumentedNotice(file, text) {
		reason = documentsReason
	}
	if reason == "" {
		reason = copies.releasedFile(file)
	}
	if reason == "" {
		reason = copies.thirdPartyReasonFor(file)
	}
	if reason == "" && copies.hasForeignImportPath(file, text) {
		reason = importReason
	}
	if reason == "" && copies.isPackageCopy(file, text) {
		reason = packageReason
	}
	if reason != "" && copies.carriesOwnNotice(file, text) {
		return ""
	}
	return reason
}

func (copies *Judge) carriesOwnNotice(file, text string) bool {
	return slices.ContainsFunc(holderNames(strings.Join(fileComments(file, text), "\n")), copies.identity().owns)
}

func (copies *Judge) folderReason(folder string) string {
	if folder == "." || folder == "/" || folder == "" {
		return ""
	}
	known, checked := copies.folders[folder]
	if !checked {
		if known = copies.folderReason(path.Dir(folder)); known == "" {
			known = copies.judgeFolder(folder)
		}
		copies.folders[folder] = known
	}
	return known
}

func (copies *Judge) judgeFolder(folder string) string {
	name := path.Base(folder)
	switch {
	case installFolders[name]:
		return installedReason
	case strings.HasPrefix(name, "version-") && isDocusaurusSnapshot(path.Dir(folder)):
		return snapshotReason
	case copies.isReleasedFolder(folder):
		return releaseReason
	case copies.hasForeignManifest(folder):
		return manifestReason
	case copies.isHolderFolder(folder):
		return holderReason
	case copies.hasLibraryMain(folder):
		return mainReason
	case copies.isH5PLibrary(folder):
		return h5pReason
	}
	return copies.documentedOrigin(folder)
}

func isDocusaurusSnapshot(folder string) bool {
	name := path.Base(folder)
	return name == "versioned_docs" || strings.HasSuffix(name, "_versioned_docs")
}

// namesLibrary tells whether a name can stand for a library other than this project.
func (copies *Judge) namesLibrary(name string) bool {
	product := productName(name)
	first, _, _ := strings.Cut(strings.ToLower(name), "-")
	return len(product) > 1 && !commonFileNames[product] && !ownRelease[product] && !ownRelease[first] &&
		!copies.identity().names[product] && !copies.identity().ownsWord(name)
}

func (copies *Judge) isReleasedFolder(folder string) bool {
	parent, name := path.Dir(folder), path.Base(folder)
	if !strings.ContainsAny(name, "0123456789") || ownVersionFolder.MatchString(folder+"/") {
		return false
	}
	if match := releasedName.FindStringSubmatch(name); match != nil {
		// Two numbers also name a revision of the project's own page, such as checkout-v2.1.
		return isLibraryRelease(match[2]) && copies.namesLibrary(match[1])
	}
	// prettier/1.15.1/ among the served libraries. Four small numbers can be the address of a device.
	return bareRelease.MatchString(name) && isLibraryRelease(name) && net.ParseIP(name) == nil && libraryPath.MatchString(path.Dir(parent)+"/") && copies.namesLibrary(path.Base(parent))
}

func isLibraryRelease(number string) bool {
	return strings.Count(number, ".") > 1 && !namedDay.MatchString(number)
}

// releasedFile covers fast-csv@4.3.6.js, a file that a project names after the release it downloaded.
func (copies *Judge) releasedFile(file string) string {
	if !isPlainScript(file) || !strings.ContainsAny(path.Base(file), "0123456789") || ownVersionFolder.MatchString(file) {
		return ""
	}
	match := releasedName.FindStringSubmatch(strings.TrimSuffix(path.Base(file), path.Ext(file)))
	if match == nil || !isLibraryRelease(match[2]) || !copies.namesLibrary(match[1]) {
		return ""
	}
	return releaseReason
}

// hasForeignManifest needs the package and its repository to carry the same name, which is not this project's, and a
// licence or a place inside a folder for libraries. A package that the project's own team moved here has neither, and an
// assets folder with a manifest is itself the front end.
func (copies *Judge) hasForeignManifest(folder string) bool {
	for _, file := range copies.identity().manifests[folder] {
		var manifest struct {
			Name       string
			Homepage   string
			Private    bool
			Resolved   string          `json:"_resolved"`
			Resolution json.RawMessage `json:"_resolution"`
			Repository json.RawMessage
		}
		if json.Unmarshal([]byte(copies.text(file)), &manifest) != nil {
			continue
		}
		if manifest.Resolved != "" || len(manifest.Resolution) > 0 {
			return true
		}
		address := stringOrField(manifest.Repository, "url")
		if address == "" {
			address = manifest.Homepage
		}
		match := hostedSource.FindStringSubmatch(address)
		if match == nil {
			continue
		}
		repository := strings.TrimSuffix(match[2], ".git")
		// Published under another scope than its repository's owner: a fork that somebody maintains, often this project.
		if scope, _, scoped := strings.Cut(manifest.Name, "/"); scoped && productName(scope) != productName(match[1]) {
			continue
		}
		if manifest.Private || copies.isWorkspace(folder) || !copies.namesLibrary(repository) || copies.identity().owns(strings.ToLower(match[1])) {
			continue
		}
		if productName(path.Base(manifest.Name)) == productName(repository) && (libraryPath.MatchString(path.Dir(folder)+"/") || copies.hasLicenseFile(folder)) {
			return true
		}
	}
	return false
}

// isWorkspace tells whether the project lists folder among its own packages. A fork there is maintained here.
func (copies *Judge) isWorkspace(folder string) bool {
	if copies.workspaces == nil {
		copies.workspaces = copies.workspacePatterns()
	}
	// Workspace declarations can exclude a directory and later add it back.
	for _, entry := range slices.Backward(copies.workspaces) {
		pattern, excluded := strings.CutPrefix(entry, "!")
		if parent, deep := strings.CutSuffix(pattern, "/**"); deep {
			if strings.HasPrefix(folder, parent+"/") {
				return !excluded
			}
			continue
		}
		if matched, _ := path.Match(pattern, folder); matched {
			return !excluded
		}
	}
	return false
}

func (copies *Judge) workspacePatterns() []string {
	var root struct{ Workspaces json.RawMessage }
	var lists struct{ Packages []string }
	patterns := []string{}
	if json.Unmarshal([]byte(copies.text("package.json")), &root) == nil && json.Unmarshal(root.Workspaces, &patterns) != nil {
		json.Unmarshal(root.Workspaces, &lists)
	}
	patterns = append(patterns, lists.Packages...)
	lists.Packages = nil
	json.Unmarshal([]byte(copies.text("lerna.json")), &lists)
	patterns = append(patterns, lists.Packages...)
	if text := copies.text("pnpm-workspace.yaml"); text != "" {
		patterns = append(patterns, sharedcore.PnpmPatternsIfValid(text)...)
	}
	for index, pattern := range patterns {
		glob, excluded := strings.CutPrefix(pattern, "!")
		glob = strings.TrimSuffix(strings.TrimPrefix(glob, "./"), "/")
		if excluded {
			glob = "!" + glob
		}
		patterns[index] = glob
	}
	return patterns
}

func (copies *Judge) hasLicenseFile(folder string) bool {
	return slices.ContainsFunc(rootLicenses, func(name string) bool {
		return copies.files.FileExists(copies.root + "/" + folder + "/" + name)
	})
}

// isHolderFolder recognises closure-library/ full of files by the authors of the Closure Library.
func (copies *Judge) isHolderFolder(folder string) bool {
	name := productName(path.Base(folder))
	return name != "" && copies.identity().confined[folder] == name
}

func (copies *Judge) thirdPartyReasonFor(file string) string {
	if lower := strings.ToLower(file); !strings.Contains(lower, "party") && !strings.Contains(lower, "vendor") {
		return ""
	}
	segments := strings.Split(file, "/")
	for index, segment := range segments[:len(segments)-1] {
		if !thirdPartyFolder.MatchString(segment) {
			continue
		}
		root := strings.Join(segments[:index+1], "/")
		if copies.isIndependent(root, root+"/"+segments[index+1]) {
			return thirdPartyReason
		}
		return ""
	}
	return ""
}

// Enough files to find one that uses the project.
const maxUnitFiles = 12

// isIndependent tells whether the code of one library below root uses nothing of the project.
func (copies *Judge) isIndependent(root, unit string) bool {
	if independent, checked := copies.independent[unit]; checked {
		return independent
	}
	files := copies.filesBelow(unit)
	if len(files) == 0 {
		files = []string{unit}
	}
	independent := copies.hasLibrarySign(root, unit, files) && !slices.ContainsFunc(files[:min(len(files), maxUnitFiles)], func(file string) bool {
		return copies.usesProject(root, file) || usesPackageNamed(copies.text(file), path.Base(unit))
	})
	copies.independent[unit] = independent
	return independent
}

// filesBelow searches a sorted inventory, because a folder for third-party code can hold thousands of libraries.
func (copies *Judge) filesBelow(folder string) []string {
	if copies.sorted == nil {
		copies.sorted = slices.Sorted(slices.Values(copies.inventory()))
	}
	start, _ := slices.BinarySearch(copies.sorted, folder+"/")
	// The character after the slash sorts behind every file of the folder.
	end, _ := slices.BinarySearch(copies.sorted, folder+"0")
	return copies.sorted[start:end]
}

// A module wrapper that only libraries need, because they do not know how they are loaded.
var universalModule = regexp.MustCompile(`typeof (?:exports|define)\b`)

var namesOriginal = regexp.MustCompile(`(?i)\b(?:copy of|(?:copied|taken|vendored) from)\b`)

// hasLibrarySign asks for more than the name of the folder: the project's own wrapper around a service, which imports
// nothing or only a framework, sits there too.
func (copies *Judge) hasLibrarySign(root, unit string, files []string) bool {
	if len(files) > 1 || copies.hasForeignLicense(root, true) || len(copies.identity().manifests[unit]) > 0 {
		return true
	}
	file := files[0]
	if copies.files.FileExists(copies.root+"/"+strings.TrimSuffix(file, path.Ext(file))+".min.js") || copies.isListedAsForeign(root, file) {
		return true
	}
	text := copies.text(file)
	notice := strings.Join(fileComments(file, text), "\n")
	return licenseWord.MatchString(notice) || releaseNumber.MatchString(notice) || namesOriginal.MatchString(notice) || universalModule.MatchString(firstBytes(text, markedBytes))
}

// isListedAsForeign reads the README of the folder: it names the file and links the repository of another project.
func (copies *Judge) isListedAsForeign(root, file string) bool {
	text := copies.text(root + "/README.md")
	return strings.Contains(text, path.Base(file)) && slices.ContainsFunc(hostedSource.FindAllStringSubmatch(text, -1), func(match []string) bool {
		return !copies.identity().owns(strings.ToLower(match[1]))
	})
}

// usesPackageNamed recognises third-party/stripe/charge.ts, which the project wrote around the package stripe.
func usesPackageNamed(text, unit string) bool {
	name := productName(unit)
	return slices.ContainsFunc(quotedImport.FindAllStringSubmatch(text, -1), func(match []string) bool {
		return !strings.HasPrefix(match[1], ".") && name != "" && strings.Contains(productName(strings.ReplaceAll(match[1], "/", "")), name)
	})
}

var (
	quotedImport = regexp.MustCompile(`(?m)(?:\bfrom|\bimport|\brequire\s*\(|\bimport\s*\()\s*["']([^"'\n]+)["']`)
	importLine   = regexp.MustCompile(`(?m)^\s*(?:import|from|using|use)\s+(?:static\s+)?([\w.:\\]+)`)
	goImport     = regexp.MustCompile(`(?m)^\s*(?:import\s+)?(?:[\w.]+\s+)?"([\w.-]+\.[\w-]+/[^"\s]+)"`)
)

// usesProject tells whether file, inside the folder root, imports something of the project from outside that folder.
func (copies *Judge) usesProject(root, file string) bool {
	text := copies.text(file)
	for _, match := range quotedImport.FindAllStringSubmatch(text, -1) {
		if copies.isProjectModule(root, file, match[1]) {
			return true
		}
	}
	names := importLine
	if path.Ext(file) == ".go" {
		names = goImport
	} else if slices.Contains(scriptExtensions, path.Ext(file)) {
		return false
	}
	for _, match := range names.FindAllStringSubmatch(text, -1) {
		if copies.identity().ownsWord(match[1]) {
			return true
		}
	}
	return false
}

func (copies *Judge) isProjectModule(root, file, specifier string) bool {
	if strings.HasPrefix(specifier, ".") {
		target := path.Join(path.Dir(file), specifier)
		return target != root && !strings.HasPrefix(target, root+"/")
	}
	first, _, _ := strings.Cut(specifier, "/")
	if first == "" || first == "@" || first == "src" || strings.ContainsAny(first[:1], "~#$") {
		return true
	}
	if copies.identity().ownsWord(first) {
		return true
	}
	// A base URL lets code import core/request, a folder beside or above the library.
	if strings.HasPrefix(first, "@") || first == specifier {
		return false
	}
	for folder := path.Dir(root); ; folder = path.Dir(folder) {
		if copies.files.DirectoryExists(copies.root + "/" + folder + "/" + first) {
			return true
		}
		if folder == "." || folder == "/" {
			return false
		}
	}
}

// hasLibraryMain recognises ace/ with ace.js by Ajax.org in it: the modes and themes beside it carry no notice.
func (copies *Judge) hasLibraryMain(folder string) bool {
	name := path.Base(folder)
	if !servedLibrary.MatchString(folder+"/") && !vendorPath.MatchString(folder+"/") || !copies.namesLibrary(name) {
		return false
	}
	for _, main := range []string{name + ".js", "jquery." + name + ".js", name + ".min.js", "jquery." + name + ".min.js"} {
		file := folder + "/" + main
		if !copies.files.FileExists(copies.root + "/" + file) {
			continue
		}
		for _, comment := range headerComments(copies.text(file)) {
			if origin := copies.attribution(comment); origin != nil && origin.foreign && !origin.program {
				return true
			}
		}
	}
	return false
}

// Shorter files of that name are more often a wrapper that sets the package up.
const minPackageLines = 200

// What a distributed build says about itself. A site's own script can carry the name of the package that it uses.
var distributedBuild = regexp.MustCompile(`(?i)\bversion\b["']?\s*[:=]?\s*["'\x60]?v?\d+\.\d+|typeof (?:exports|define|module)\b|\blicen[cs]ed?\b`)

// isPackageCopy recognises libs/luxon.js in a project that installs luxon.
func (copies *Judge) isPackageCopy(file, text string) bool {
	if !isPlainScript(file) || !libraryPath.MatchString(file) {
		return false
	}
	name := productName(path.Base(file))
	if !copies.identity().dependencies[name] || commonFileNames[name] || strings.Count(text, "\n") < minPackageLines ||
		!distributedBuild.MatchString(text[:min(len(text), markedBytes)]) {
		return false
	}
	for _, match := range quotedImport.FindAllStringSubmatch(text, -1) {
		if strings.HasPrefix(match[1], "../") || productName(path.Base(match[1])) == name {
			return false
		}
	}
	return true
}

var importPathComment = regexp.MustCompile(`(?m)^package \w+ // import "([^"\n]+)"`)

// hasForeignImportPath reads the import path that a Go package declares for itself, in its doc.go or in file.
func (copies *Judge) hasForeignImportPath(file, text string) bool {
	if path.Ext(file) != ".go" {
		return false
	}
	folder := path.Dir(file)
	foreign, checked := copies.importPaths[folder]
	if !checked {
		foreign = copies.declaresForeignPath(folder, copies.text(folder+"/doc.go"))
		copies.importPaths[folder] = foreign
	}
	return foreign || copies.declaresForeignPath(folder, text)
}

// A file written for another module, to be compiled there, sits in a folder with another name.
func (copies *Judge) declaresForeignPath(folder, text string) bool {
	declared := importPathComment.FindStringSubmatch(text)
	return declared != nil && path.Base(declared[1]) == path.Base(folder) && !copies.identity().ownsWord(declared[1])
}
