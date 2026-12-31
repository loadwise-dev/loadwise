package corerules

import (
	"encoding/json"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const electronPageReason = "An Electron window opens this page, and desktop windows ignore the zoom limits of the viewport tag. Check whether a phone or a browser opens it too."

// The scripts that commonly open the windows of an application, beside the page or at the root of the package.
var windowScripts = []string{"main.js", "main.ts", "index.js", "index.ts", "electron.js", "background.js", "background.ts"}

var opensWindow = regexp.MustCompile(`\bload(?:File|URL)\(([^;]*?)([\w./-]*\.html?)\b`)
var joinedPath = regexp.MustCompile(`(?s)\b(?:join|resolve)\((.*)$`)
var quotedFolder = regexp.MustCompile(`^["'\x60]([\w./-]+)["'\x60]$`)

// Packages that also run on phones, where the limit works.
var mobilePackage = regexp.MustCompile(`"(?:@capacitor/|cordova|@ionic/|react-native")`)
var webScript = regexp.MustCompile(`(?i)\bweb(?:app|site)?\b`)

// What a page tells browsers, phones and search engines about itself.
var publishedPage = regexp.MustCompile(`(?i)\brel=["']?(?:manifest|canonical|apple-touch-icon)\b|["']?apple-mobile-web-app|["']og:`)

func opensInElectron(context *RuleContext) bool {
	fileSystem, page := context.FileSystem, tspath.NormalizePath(context.Document.File)
	if fileSystem == nil || !context.Document.StandaloneHtml || !isAbsolutePath(page) || publishedPage.MatchString(context.Document.Text) {
		return false
	}
	directory := nearestPackage(fileSystem, page)
	if directory == "" {
		return false
	}
	text, ok := fileSystem.ReadFile(tspath.CombinePaths(directory, "package.json"))
	if !ok || !strings.Contains(text, `"electron`) || mobilePackage.MatchString(text) {
		return false
	}
	var manifest struct {
		Main            string         `json:"main"`
		Scripts         map[string]any `json:"scripts"`
		Dependencies    map[string]any `json:"dependencies"`
		DevDependencies map[string]any `json:"devDependencies"`
	}
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return false
	}
	// A script such as build:web makes a site from the same pages.
	for name := range manifest.Scripts {
		if webScript.MatchString(name) {
			return false
		}
	}
	dependsOn := func(name string) bool {
		return manifest.Dependencies[name] != nil || manifest.DevDependencies[name] != nil
	}
	// electron-vite builds the pages of this folder for Electron windows only.
	if dependsOn("electron-vite") && strings.HasPrefix(page, directory+"/src/renderer/") {
		return true
	}
	return dependsOn("electron") && (windowScriptOpens(fileSystem, directory, manifest.Main, page) ||
		electronModuleLoadsPage(fileSystem, directory, page))
}

var fileURLAssignment = regexp.MustCompile(`(?m)\b([A-Za-z_$][\w$]*)\s*[:=]\s*['"]file://['"]\s*\+\s*(?:__dirname|import\.meta\.dirname)\s*\+\s*['"](/[^'"\n]+\.html?)['"]`)
var loadURLCall = regexp.MustCompile(`\bloadURL\s*\(([^;\n)]*)`)

// electronModuleLoadsPage handles Electron apps that define a file:// URL with __dirname or import.meta.dirname in one
// module and pass that property to loadURL in another.
func electronModuleLoadsPage(fileSystem vfs.FS, directory, page string) bool {
	if !strings.HasPrefix(page, directory+"/") {
		return false
	}
	var urlProps []string
	var loadArgs []string
	remaining := maxLanguageSources
	searchSourceFolderExcept(fileSystem, directory, &remaining, func(string, vfs.DirEntry) bool { return false }, func(source string) bool {
		if !strings.Contains(source, "file://") && !strings.Contains(source, "loadURL") {
			return false
		}
		clean := withoutComments(source)
		for _, match := range fileURLAssignment.FindAllStringSubmatch(clean, -1) {
			suffix := strings.TrimLeft(match[2], "/")
			if strings.Contains(suffix, "/") && strings.HasSuffix(page, "/"+suffix) {
				urlProps = append(urlProps, match[1])
			}
		}
		for _, match := range loadURLCall.FindAllStringSubmatch(clean, -1) {
			loadArgs = append(loadArgs, match[1])
		}
		return false
	})
	for _, prop := range urlProps {
		pattern := regexp.MustCompile(`\b` + regexp.QuoteMeta(prop) + `\b`)
		for _, arg := range loadArgs {
			if pattern.MatchString(arg) {
				return true
			}
		}
	}
	return false
}

func windowScriptOpens(fileSystem vfs.FS, directory, mainScript, page string) bool {
	var scripts []string
	if mainScript != "" {
		scripts = append(scripts, tspath.CombinePaths(directory, mainScript))
	}
	for _, name := range windowScripts {
		scripts = append(scripts, tspath.CombinePaths(directory, name), tspath.CombinePaths(tspath.GetDirectoryPath(page), name))
	}
	for _, script := range scripts {
		script = tspath.NormalizePath(script)
		if !fileSystem.FileExists(script) {
			continue
		}
		source, err := system.ReadBoundedSource(fileSystem, script, "Electron window script")
		if err == nil && opensPage(withoutComments(source), tspath.GetDirectoryPath(script), directory, page) {
			return true
		}
	}
	return false
}

func opensPage(source, scriptDirectory, packageDirectory, page string) bool {
	for _, call := range opensWindow.FindAllStringSubmatch(source, -1) {
		before, name := call[1], strings.TrimLeft(call[2], "/")
		// Electron resolves a bare name from the root of the application.
		base := packageDirectory
		if strings.Contains(before, "__dirname") {
			base = scriptDirectory
		}
		folders, known := joinedFolders(before)
		if known && tspath.NormalizePath(tspath.CombinePaths(base, folders+name)) == page {
			return true
		}
	}
	return false
}

// joinedFolders are the folders that path.join(__dirname, 'views', 'index.html') names before the page. They are not
// known when a variable names one of them.
func joinedFolders(before string) (folders string, known bool) {
	joined := joinedPath.FindStringSubmatch(before)
	if joined == nil {
		return "", true
	}
	arguments := strings.Split(joined[1], ",")
	for index, argument := range arguments[:len(arguments)-1] {
		folder := quotedFolder.FindStringSubmatch(strings.TrimSpace(argument))
		switch {
		case folder != nil:
			folders += folder[1] + "/"
		case index > 0:
			return "", false
		}
	}
	return folders, true
}
