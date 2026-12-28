package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Takumi and Satori draw a component to an image, so no browser or screen reader ever reads its markup.
var bitmapRendererName = jsre.MustCompile(`\.(?:takumi|satori)\.vue$`, "i")

// nuxt-og-image draws every component of this folder, whatever its file name says.
var ogImageFolder = jsre.MustCompile(`(?:^|\/)components\/OgImage\/[^?]*\.vue$`, "")
var ogImagePackages = []string{"nuxt-og-image", "@nuxtjs/seo"}

// isBitmapTemplate reports whether the component is rendered to a picture instead of a page.
func isBitmapTemplate(fileSystem vfs.FS, file string) bool {
	normalized := strings.ReplaceAll(file, "\\", "/")
	if bitmapRendererName.Test(normalized) {
		return true
	}
	if fileSystem == nil || !isAbsolutePath(file) || !ogImageFolder.Test(normalized) {
		return false
	}
	for _, name := range ogImagePackages {
		if secexposure.ProjectDeclares(fileSystem, normalized, name) {
			return true
		}
	}
	return false
}
