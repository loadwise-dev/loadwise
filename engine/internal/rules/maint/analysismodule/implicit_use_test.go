package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// implicitReason returns the reason a finding gets in a project with these texts.
func implicitReason(ruleID, file string, texts map[string]string) string {
	onDisk := map[string]string{"/repo/" + file: "export {}"}
	inventory := []string{file}
	for name, text := range texts {
		onDisk["/repo/"+name] = text
		inventory = append(inventory, name)
	}
	finding := rule.NewFinding(file, 1, 1, ruleID, "message")
	finding.Set("fix", "edit")
	explainImplicitUse(scannedProject{root: "/repo", fileSystem: vfstest.FromMap(onDisk, true)}, inventory, []*rule.Finding{finding})
	reason := finding.String("contextualReason")
	if _, hasFix := finding.Get("fix"); reason != "" && hasFix {
		return "a hidden finding with an edit"
	}
	return reason
}

func TestUnreferencedFilesOfAGenerator(t *testing.T) {
	for file, want := range map[string]string{
		"api/generated/client.ts":         generatedFolderReason,
		"web/__generated__/deep/types.ts": generatedFolderReason,
		"Generated/list.js":               generatedFolderReason,
		"src/generated.ts":                "",
		"src/generated-reports/list.ts":   "",
		"src/regenerated/list.ts":         "",
	} {
		if got := implicitReason("unreferenced-file", file, nil); got != want {
			t.Errorf("%s: reason = %q", file, got)
		}
	}
	if got := implicitReason("unused-export", "api/generated/client.ts", nil); got != "" {
		t.Errorf("an export: reason = %q", got)
	}
}

func TestNuxtAutoImports(t *testing.T) {
	nuxt4 := `{"dependencies":{"nuxt":"^4.1.0"}}`
	custom := map[string]string{
		"shop/package.json": nuxt4,
		"shop/nuxt.config.ts": `const mode = process.env.MODE
export default defineNuxtConfig({
  ...(mode ? { ssr: false } : {}),
  srcDir: 'client/',
  imports: { dirs: ['./models', '~/stores/**', '@/rules/*/index.ts', '~~/common', mode], imports: [{ name: 'x', from: 'y' }] },
})`,
	}
	plain := map[string]string{"shop/package.json": nuxt4, "shop/nuxt.config.mjs": `export default { ssr: false }`}
	version2 := map[string]string{"shop/package.json": `{"dependencies":{"nuxt":"^2.15.0"}}`, "shop/nuxt.config.js": `export default {}`}
	version3 := map[string]string{"shop/package.json": `{"devDependencies":{"nuxt":"~3.9.0"}}`, "shop/nuxt.config.ts": `export default defineNuxtConfig({})`}
	turnedOff := map[string]string{"shop/package.json": nuxt4, "shop/nuxt.config.ts": `export default defineNuxtConfig({ imports: { autoImport: false, dirs: ['models'] } })`}
	unscanned := map[string]string{"shop/package.json": nuxt4, "shop/nuxt.config.ts": `export default defineNuxtConfig({ imports: { scan: false } })`}
	for _, example := range []struct {
		file     string
		texts    map[string]string
		imported bool
	}{
		{"shop/client/models/cart.ts", custom, true},
		{"shop/client/models/deep/cart.ts", custom, false},
		{"shop/client/models/deep/index.ts", custom, true},
		{"shop/client/stores/deep/er/cart.ts", custom, true},
		{"shop/client/rules/tax/index.ts", custom, true},
		{"shop/common/money.ts", custom, true},
		{"shop/client/composables/useCart.ts", custom, true},
		{"shop/client/services/cart.ts", custom, false},
		{"shop/composables/useCart.ts", custom, false},
		{"admin/client/models/cart.ts", custom, false},
		{"shop/app/utils/money.ts", plain, true},
		{"shop/composables/useCart.ts", plain, true},
		{"shop/composables/cart/index.ts", plain, true},
		{"shop/composables/cart/parts.ts", plain, false},
		{"shop/shared/utils/money.ts", plain, true},
		{"shop/shared/types/money.ts", plain, true},
		{"shop/shared/money.ts", plain, false},
		{"shop/server/utils/deep/mail.ts", plain, true},
		{"shop/lib/money.ts", plain, false},
		{"shop/shared/utils/money.ts", version3, false},
		{"shop/utils/money.ts", version3, true},
		{"shop/utils/money.ts", version2, false},
		{"shop/utils/money.ts", turnedOff, false},
		{"shop/models/cart.ts", turnedOff, false},
		{"shop/utils/money.ts", unscanned, false},
		{"shop/utils/money.ts", map[string]string{"shop/package.json": nuxt4}, false},
		{"shop/utils/money.ts", map[string]string{"shop/nuxt.config.ts": `export default defineNuxtConfig(`}, true},
	} {
		for _, ruleID := range []string{"unused-export", "unreferenced-file"} {
			reason := implicitReason(ruleID, example.file, example.texts)
			if (reason == nuxtReason) != example.imported || !example.imported && reason != "" {
				t.Errorf("%s %s: reason = %q", ruleID, example.file, reason)
			}
		}
	}
	if reason := implicitReason("unused-dependency", "shop/utils/money.ts", plain); reason != "" {
		t.Errorf("another rule: reason = %q", reason)
	}
}

func TestImportPluginFolders(t *testing.T) {
	const options = `({ dirs: ['./src/hooks', "src/stores/**", '!src/old'], presets: ['react'] })`
	plugin := map[string]string{"web/vite.config.ts": `import AutoImport from 'unplugin-auto-import/vite'
export default { plugins: [AutoImport` + options + `] }`}
	unimport := map[string]string{"web/vite.config.ts": `import unimport from "unimport/unplugin"
export default { plugins: [unimport.vite` + options + `] }`}
	other := map[string]string{"web/vite.config.ts": `import scan from 'folder-scan'
export default { plugins: [scan` + options + `] }`}
	for _, example := range []struct {
		file     string
		texts    map[string]string
		imported bool
	}{
		{"web/src/hooks/useCart.ts", plugin, true},
		{"web/src/hooks/useCart.ts", unimport, true},
		{"web/src/stores/deep/cart.ts", plugin, true},
		{"web/src/hooks/deep/useCart.ts", plugin, false},
		{"web/src/old/useCart.ts", plugin, false},
		{"src/hooks/useCart.ts", plugin, false},
		{"web/src/hooks/useCart.ts", other, false},
	} {
		if reason := implicitReason("unreferenced-file", example.file, example.texts); (reason == importPluginReason) != example.imported {
			t.Errorf("%s: reason = %q", example.file, reason)
		}
	}
}
