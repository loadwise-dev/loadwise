package corerules

import (
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const maxSiblingScripts = 12

var rendererScript = regexp.MustCompile(`\.(?:sh|py|rb|[cm]?[jt]sx?)$`)

// These turn markup into a picture: Open Graph card renderers and browsers told to take a screenshot.
var imageRenderer = regexp.MustCompile(`\bsatori\b|\bImageResponse\b|\bcreateOpenGraphImage\b|@takumi-rs/|@resvg/|--screenshot=|\.screenshot\(`)

// Such a script can also import a logo or photograph the live page, so the file or its folder has to be named after a
// picture.
var pictureName = regexp.MustCompile(`(?i:(?:^|[/_.-])(?:og|open-?graph|social|share|thumbnails?|covers?|posters?|banners?|images?|cards?)(?:[/_.-]|$))|(?:OG|OpenGraph|Og|Image|Thumbnail|Poster|Cover|Banner)(?:[A-Z./]|$)`)

// A script that also serves the page shows it to people, whatever else it takes pictures of.
var servesPages = regexp.MustCompile(`\bcreateServer\(|\bexpress\(\)|\.listen\(|\bBun\.serve\(`)
var markupFile = regexp.MustCompile(`\.(?:html?|[jt]sx)$`)

// drawnToImageReason: a script beside the file names it and renders it to a picture, so what people need is a text
// for the picture where it is shown.
func drawnToImageReason(context *RuleContext) string {
	file := tspath.NormalizePath(context.Document.File)
	if !isAbsolutePath(file) {
		file = tspath.NormalizePath(context.Document.SourcePath)
	}
	// A Windows device path such as `\\.\nul` lies in no folder that can be listed.
	if context.FileSystem == nil || !isAbsolutePath(file) || strings.HasPrefix(file, "//./") || !markupFile.MatchString(file) ||
		!pictureName.MatchString(tspath.GetBaseFileName(tspath.GetDirectoryPath(file))+"/"+tspath.GetBaseFileName(file)) {
		return ""
	}
	if siblingDrawsImage(context.FileSystem, file) {
		return "A script in this folder renders this markup to an image. Check the text given where the image is shown."
	}
	return ""
}

func siblingDrawsImage(fileSystem vfs.FS, file string) bool {
	name := tspath.GetBaseFileName(file)
	stem := strings.TrimSuffix(name, tspath.GetAnyExtensionFromPath(name, nil, false))
	for _, renderer := range imageRenderers(fileSystem, tspath.GetDirectoryPath(file)) {
		if renderer.name != name && namesMarkup(renderer.source, name, stem) {
			return true
		}
	}
	return false
}

type imageRendererScript struct{ name, source string }

var folderRenderersKey = rule.NewKey[*sync.Map]("a11y.folder-image-renderers") // folder -> []imageRendererScript

// imageRenderers reads a folder's scripts once per scan where programs may share what they read.
func imageRenderers(fileSystem vfs.FS, directory string) []imageRendererScript {
	carrier, ok := fileSystem.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		return readImageRenderers(fileSystem, directory)
	}
	shared := folderRenderersKey.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	if known, ok := shared.Load(directory); ok {
		return known.([]imageRendererScript)
	}
	renderers := readImageRenderers(fileSystem, directory)
	shared.Store(directory, renderers)
	return renderers
}

func readImageRenderers(fileSystem vfs.FS, directory string) []imageRendererScript {
	var renderers []imageRendererScript
	read := 0
	for _, script := range fileSystem.GetAccessibleEntries(directory).Files {
		if !rendererScript.MatchString(script) {
			continue
		}
		if read++; read > maxSiblingScripts {
			break
		}
		source, err := system.ReadBoundedSource(fileSystem, tspath.CombinePaths(directory, script), "Image renderer")
		if err == nil && imageRenderer.MatchString(source) && !servesPages.MatchString(source) {
			renderers = append(renderers, imageRendererScript{script, source})
		}
	}
	return renderers
}

// namesMarkup: the script imports the component, names the page, or takes the name of a page as its argument.
func namesMarkup(source, name, stem string) bool {
	if strings.HasSuffix(name, "sx") {
		return strings.Contains(source, `"./`+stem+`"`) || strings.Contains(source, `'./`+stem+`'`)
	}
	return strings.Contains(source, name) || strings.Contains(source, "$1.html") || strings.Contains(source, "*.html")
}
