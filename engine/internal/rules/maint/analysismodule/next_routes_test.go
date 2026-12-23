package analysismodule

import "testing"

func TestNextAppRoutesWithWorkspaceDependency(t *testing.T) {
	contents := map[string]string{
		"package.json":              `{"dependencies":{"next":"16"}}`,
		"apps/site/package.json":    `{"name":"site"}`,
		"apps/site/next.config.mjs": "export default {}",
		"apps/other/package.json":   `{"name":"other"}`,
	}
	files := []string{
		"apps/site/app/products/[id]/page.tsx",
		"apps/site/app/(store)/orders/[id]/route.ts",
		"apps/site/app/products/[id]/helper.ts",
		"apps/site/app/_private/page.tsx",
		"apps/site/lib/app/page.tsx",
		"apps/other/app/products/[id]/page.tsx",
	}
	inventory := append([]string{"apps/site/package.json", "apps/other/package.json", "apps/site/next.config.mjs", "package.json"}, files...)
	assertEntryPoints(t, "/project", contents, inventory, files, files[:2], files[2:])
	inventory[2] = "apps/site/docs/next.config.mjs"
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
	inventory[2] = "apps/site/next.config.mjs"
	contents["package.json"] = `{}`
	assertEntryPoints(t, "/project", contents, inventory, files, nil, files)
}
