package analysismodule

import (
	"slices"
	"testing"
)

func TestWindowsAndMacosPlatformVariantsShareTheirImport(t *testing.T) {
	groups := groupPlatformVariants([]string{"src/Provider.tsx", "src/Provider.windows.tsx", "src/Provider.macos.tsx", "src/Provider.desktop.tsx"})
	others := groups.of("src/Provider.tsx")
	slices.Sort(others)
	if want := []string{"src/Provider.macos.tsx", "src/Provider.windows.tsx"}; !slices.Equal(others, want) {
		t.Errorf("got %q, want %q", others, want)
	}
}

func TestDesktopVariantsNeedAReactNativePackage(t *testing.T) {
	packages := map[string]bool{".": false, "app": true}
	for file, want := range map[string]bool{"app/src/Menu.windows.tsx": true, "scripts/shell.windows.ts": false} {
		if got := nearestPackageIsNative(packages, file); got != want {
			t.Errorf("%s: got %v, want %v", file, got, want)
		}
	}
}
