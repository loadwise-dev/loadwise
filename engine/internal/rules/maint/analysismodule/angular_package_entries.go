package analysismodule

import "github.com/loadwise-dev/loadwise/engine/internal/jsre"

// ng-packagr builds an Angular library from the entry file its configuration names, so what that file exports is the
// public API of the library.
var angularPackageConfig = jsre.MustCompile(`^ng-package(?:\.[\w-]+)*\.json$`, "")

// defaultAngularEntry is the entry file of a configuration that names none.
const defaultAngularEntry = "src/public_api.ts"

func angularPackageEntry(config jsonObject) string {
	library, _ := asJSONObject(valueOf(config, "lib"))
	if library == nil {
		return defaultAngularEntry
	}
	if entry, isText := valueOf(library, "entryFile").(string); isText {
		return entry
	}
	return defaultAngularEntry
}
