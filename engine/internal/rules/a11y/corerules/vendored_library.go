package corerules

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const vendoredLibraryReason = "A folder above holds a library's own file and a licence that is not the project's, among served or third-party files, so this page sits in a copy of that library. Check the library before editing the copy."

// Folders that projects serve as they are, or keep other people's code in. A package of a workspace is not in one.
var servedFolder = regexp.MustCompile(`(?i)^(?:public|static|resources?|libs?|libraries|vendors?|third[-_]?party|thirdpart|externals?|jscripts|www|assets)$`)

var licenceFileName = regexp.MustCompile(`(?i)^(?:(?:licen[sc]e|copying)(?:\.(?:md|txt))?|licen[sc]e[-_]\w+\.txt)$`)
var rootOwnerFile = regexp.MustCompile(`(?i)^(?:readme(?:\.\w+)?|package\.json|composer\.json)$`)

// Licences and manifests write a company with or without its legal form.
var companyForm = regexp.MustCompile(` (?:inc|llc|ltd|limited|gmbh|corp|corporation|bv|ag|sas|sarl|srl|pty|plc)$`)
var declaredPackageFile = regexp.MustCompile(`(?i)^(?:package|composer)\.json$`)

// The licence texts of the Free Software Foundation name it, not whoever wrote the library.
var copyrightHolder = regexp.MustCompile(`(?i)copyright[ \t]*(?:\(c\)|©)[ \t]*(?:\d{4}(?:[ \t]*[-–,][ \t]*(?:\d{4}|present))*,?[ \t]*)?(?:by[ \t]+)?(\p{L}[\p{L} .'-]{2,40})`)

var folderVersion = regexp.MustCompile(`[-_.]v?\d[\d._]*$`)
var libraryFile = regexp.MustCompile(`(?i)^(.+?)(?:\.min)?\.(?:js|css|php)$`)

// Where a released library keeps its own file, besides its top folder.
var releaseFolders = []string{"build", "dist", "js", "lib", "library"}

const shortestLibraryName = 4

// inVendoredLibrary looks for a copied library between the page and the project root: a folder with a licence of its
// own that holds the file the folder is named after.
func inVendoredLibrary(context *RuleContext, root string) bool {
	if root == "" {
		return false
	}
	page := tspath.NormalizePath(context.Document.File)
	relative, inside := strings.CutPrefix(page, root+"/")
	if !inside || !slices.ContainsFunc(strings.Split(tspath.GetDirectoryPath(relative), "/"), servedFolder.MatchString) {
		return false
	}
	folder := tspath.GetDirectoryPath(page)
	for level := 0; level < maxLibraryFolderLevels && strings.HasPrefix(folder, root+"/"); level++ {
		entries := context.FileSystem.GetAccessibleEntries(folder)
		if licence := slices.IndexFunc(entries.Files, licenceFileName.MatchString); licence >= 0 {
			// The nearest licence decides which code the page belongs to.
			above := strings.TrimPrefix(tspath.GetDirectoryPath(folder), root)
			return slices.ContainsFunc(strings.Split(above, "/"), servedFolder.MatchString) &&
				holdsItsNamesake(context.FileSystem, folder, entries) &&
				licensedByAnother(context.FileSystem, root, folder, entries, entries.Files[licence])
		}
		folder = tspath.GetDirectoryPath(folder)
	}
	return false
}

// holdsItsNamesake tells a release, such as charts/chart.js, from a folder that only carries a licence.
func holdsItsNamesake(fileSystem vfs.FS, folder string, entries vfs.Entries) bool {
	name := folderVersion.ReplaceAllString(strings.ToLower(tspath.GetBaseFileName(folder)), "")
	name = strings.TrimSuffix(strings.TrimSuffix(name, "-css"), "-js")
	if len(name) < shortestLibraryName || ownReleaseName.MatchString(name) {
		return false
	}
	named := func(file string) bool {
		match := libraryFile.FindStringSubmatch(file)
		if match == nil {
			return false
		}
		stem := strings.ToLower(match[1])
		return stem == name || stem == strings.TrimSuffix(name, "s")
	}
	if slices.ContainsFunc(entries.Files, named) {
		return true
	}
	return slices.ContainsFunc(entries.Directories, func(directory string) bool {
		return slices.Contains(releaseFolders, strings.ToLower(directory)) &&
			slices.ContainsFunc(fileSystem.GetAccessibleEntries(tspath.CombinePaths(folder, directory)).Files, named)
	})
}

// licensedByAnother keeps a project's own parts, which repeat its licence or name a holder that the project names.
// A licence without a holder, such as a standard licence text, can be on the project's own part.
func licensedByAnother(fileSystem vfs.FS, root, folder string, entries vfs.Entries, licenceName string) bool {
	licence := licenceHead(fileSystem, tspath.CombinePaths(folder, licenceName))
	rootLicences, rootNames := rootOwnership(fileSystem, root)
	// An unreadable licence at the root leaves the owner of the project unknown.
	if licence == "" || slices.Contains(rootLicences, "") || slices.Contains(rootLicences, strings.Join(strings.Fields(licence), " ")) {
		return false
	}
	// A fork keeps the holder of the original and adds its own.
	holders := holdersOf(licence)
	if slices.ContainsFunc(holders, func(holder string) bool { return strings.Contains(rootNames, holder) }) {
		return false
	}
	// A project without a licence does not say who it is, so only a package that declares itself counts.
	if len(rootLicences) == 0 {
		return slices.ContainsFunc(entries.Files, declaredPackageFile.MatchString)
	}
	return len(holders) > 0
}

// holdersOf are the lower-case names of who holds the copyright, without what licences write after them.
func holdersOf(licence string) (holders []string) {
	for _, match := range copyrightHolder.FindAllStringSubmatch(licence, -1) {
		holder := strings.ToLower(match[1])
		for _, tail := range []string{" all rights", " and "} {
			holder, _, _ = strings.Cut(holder, tail)
		}
		holder = companyForm.ReplaceAllString(strings.TrimRight(holder, " .'-"), "")
		if !strings.HasPrefix(holder, "free software foundation") {
			holders = append(holders, holder)
		}
	}
	return holders
}

// rootOwnership is the text of the project's licences, and everything at its root that names who owns it.
func rootOwnership(fileSystem vfs.FS, root string) (licences []string, names string) {
	var owners strings.Builder
	for _, name := range fileSystem.GetAccessibleEntries(root).Files {
		if !licenceFileName.MatchString(name) && !rootOwnerFile.MatchString(name) {
			continue
		}
		text := sharedmisc.ReadDistributionMetadata(fileSystem, tspath.CombinePaths(root, name))
		owners.WriteString(strings.ToLower(text) + "\n")
		if licenceFileName.MatchString(name) {
			licences = append(licences, strings.Join(strings.Fields(text[:min(licenceHeadBytes, len(text))]), " "))
		}
	}
	return licences, owners.String()
}
