package syncio

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

// The fixes of every site of one file are applied together, an edit two of them share once, as `loadwise fix` does.
// The expected files are what the TypeScript engine wrote for the same sources.
func TestFixesOfSeveralSitesOfOneFileCompose(t *testing.T) {
	for _, test := range []struct {
		rule    string
		markers []string
		source  string
		want    string
	}{
		{
			rule:    "node-sync-fs-in-async",
			markers: []string{"copyFileSync('a'", "copyFileSync('c'", "readdirSync('folder')", "copyFileSync(file"},
			source: "import { copyFileSync, existsSync, readdirSync } from 'node:fs'\n\nexport const restore = async () => {\n" +
				"  copyFileSync('a', 'b')\n  if (existsSync('dist')) {\n    copyFileSync('c', 'd')\n  }\n" +
				"  const files = readdirSync('folder')\n  for (const file of files) {\n    copyFileSync(file, 'out/' + file)\n  }\n}\n",
			want: "import { copyFileSync, existsSync, readdirSync } from 'node:fs'\nimport { copyFile, readdir } from 'node:fs/promises'\n\n" +
				"export const restore = async () => {\n" +
				"  await copyFile('a', 'b')\n  if (existsSync('dist')) {\n    await copyFile('c', 'd')\n  }\n" +
				"  const files = await readdir('folder')\n  for (const file of files) {\n    await copyFile(file, 'out/' + file)\n  }\n}\n",
		},
		{
			rule:    "node-sync-fs-in-async",
			markers: []string{"readFileSync(file)", "writeFileSync(file"},
			source: "import { readFileSync, writeFileSync } from 'node:fs';\n\nexport async function regenerate(file: string) {\n" +
				"  const text = readFileSync(file);\n  writeFileSync(file, text);\n}\n",
			want: "import { readFileSync, writeFileSync } from 'node:fs';\nimport { readFile, writeFile } from 'node:fs/promises';\n\n" +
				"export async function regenerate(file: string) {\n  const text = await readFile(file);\n  await writeFile(file, text);\n}\n",
		},
		{
			rule:    "node-sync-fs-in-async",
			markers: []string{"readFileSync(file)"},
			source:  "import { readFileSync } from 'node:fs';\n\nexport async function load(file: string) {\n  return readFileSync(file);\n}\n",
			want:    "import { readFile } from 'node:fs/promises';\n\nexport async function load(file: string) {\n  return await readFile(file);\n}\n",
		},
		{
			rule:    "node-sync-compression-in-async",
			markers: []string{"gunzipSync(body)", "gunzipSync(other)"},
			source: "import { gunzipSync } from 'node:zlib';\n\nexport async function unpack(body: Uint8Array, other: Uint8Array) {\n" +
				"  const first = gunzipSync(body);\n  const second = gunzipSync(other);\n  return [first, second];\n}\n",
			want: "import { gunzipSync } from 'node:zlib';\nimport { gunzip } from 'node:zlib';\nimport { promisify } from 'node:util';\n\n" +
				"export async function unpack(body: Uint8Array, other: Uint8Array) {\n" +
				"  const first = await promisify(gunzip)(body);\n  const second = await promisify(gunzip)(other);\n  return [first, second];\n}\n",
		},
		{
			rule:    "node-sync-crypto-in-async",
			markers: []string{"scryptSync(password"},
			source: "import { scryptSync } from 'node:crypto';\n\nexport async function derive(password: string, salt: string) {\n" +
				"  return scryptSync(password, salt, 64);\n}\n",
			want: "import { scryptSync } from 'node:crypto';\nimport { scrypt } from 'node:crypto';\nimport { promisify } from 'node:util';\n\n" +
				"export async function derive(password: string, salt: string) {\n  return await promisify(scrypt)(password, salt, 64);\n}\n",
		},
	} {
		project := sourcetest.NewProject(t, Builders(), map[string]string{"app.ts": test.source})
		edits := []sitefix.Edit{}
		for _, marker := range test.markers {
			fix := project.Build(t, test.rule, "app.ts", marker)
			if fix == nil || fix.Note != "" {
				t.Fatalf("%s at %q: %+v", test.rule, marker, fix)
			}
			for _, edit := range fix.Edits {
				if !slices.Contains(edits, edit) {
					edits = append(edits, edit)
				}
			}
		}
		if got := applied(test.source, edits); got != test.want {
			t.Errorf("%s:\n got %q\nwant %q", test.rule, got, test.want)
		}
	}
}
