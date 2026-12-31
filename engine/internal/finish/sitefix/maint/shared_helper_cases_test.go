package maint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/winrecording"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

const languageBody = "    const header = request.headers['accept-language'];\n" +
	"    const lang = header?.split(',')[0]?.toLowerCase();\n" +
	"    if (lang && SUPPORTED.includes(lang)) return lang;\n" +
	"    return 'en';\n"

// languageProject is three controllers with the same private method, plus the files they import.
func languageProject(header string, newline string) map[string]string {
	controller := func(name, up string) string {
		return header + strings.ReplaceAll("import { SUPPORTED } from '"+up+"languages';\n"+
			"import type { Request } from '"+up+"http';\n"+
			"export class "+name+" {\n  private detectLanguage(request: Request): string {\n"+languageBody+"  }\n\n"+
			"  greet(request: Request): string {\n    return 'hello:' + this.detectLanguage(request);\n  }\n}\n", "\n", newline)
	}
	return map[string]string{
		"src/http.ts":                         "export interface Request { headers: Record<string, string | undefined> }\n",
		"src/languages.ts":                    "export const SUPPORTED: string[] = ['en', 'ar'];\n",
		"src/orders/orders.controller.ts":     controller("OrdersController", "../"),
		"src/users/users.controller.ts":       controller("UsersController", "../"),
		"src/users/admin/admin.controller.ts": controller("AdminController", "../../"),
	}
}

// exportedHelper is the method's body as a function a project already exports.
func exportedHelper(returned string) string {
	body := strings.ReplaceAll(strings.ReplaceAll("\n"+languageBody, "\n    ", "\n  "), "'en'", "'"+returned+"'")
	return "import { SUPPORTED } from './languages';\nimport type { Request } from './http';\n\n" +
		"export function languageOf(request: Request): string {" + body + "}\n"
}

func writeAll(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// duplicateFix attaches the fix of a duplicate-implementation finding over every line of the files that holds marker.
// It returns the changes by file and the files the fix creates.
func duplicateFix(t *testing.T, root string, files map[string]string, names []string, marker string) (map[string]string, []string) {
	t.Helper()
	finding := duplicateFinding(files, names, marker)
	paths := winrecording.HostFlavor()
	Attach([]*jsv.Object{finding}, newDiskLoader(root), Options{Project: diskProject{root: root}, Paths: &paths, FS: osvfs.FS()})
	return fixedFiles(finding)
}

// duplicateFinding is a duplicate-implementation finding over every line of the files that holds marker.
func duplicateFinding(files map[string]string, names []string, marker string) *jsv.Object {
	var sites []any
	for _, name := range names {
		for index, line := range strings.Split(files[name], "\n") {
			if column := strings.Index(line, marker); column >= 0 {
				site := jsv.NewObject()
				site.Set("file", name)
				site.Set("line", float64(index+1))
				site.Set("column", float64(column+1))
				sites = append(sites, site)
			}
		}
	}
	finding := jsv.Clone(sites[0]).(*jsv.Object)
	finding.Set("related", sites[1:])
	finding.Set("ruleId", "duplicate-implementation")
	finding.Set("message", "duplicate implementation")
	return finding
}

// fixedFiles are the changes of the finding's fix by file and the files it creates.
func fixedFiles(finding *jsv.Object) (map[string]string, []string) {
	after := map[string]string{}
	created := []string{}
	fix, ok := finding.Get("fix").(*jsv.Object)
	if !ok {
		return nil, nil
	}
	changes, _ := fix.Array("changes")
	for _, item := range changes {
		change := item.(*jsv.Object)
		after[change.Str("file")] = change.Str("after")
		if change.Get("create") == true {
			created = append(created, change.Str("file"))
		}
	}
	return after, created
}

var controllerFiles = []string{"src/orders/orders.controller.ts", "src/users/users.controller.ts", "src/users/admin/admin.controller.ts"}

func TestNewMethodHelperKeepsTheHeaderAndSkipsOccupiedNames(t *testing.T) {
	root := t.TempDir()
	header := "// SPDX-License-Identifier: MIT\r\n\r\n"
	files := languageProject(header, "\r\n")
	files["src/DETECTLANGUAGE.js"] = "export {};"
	files["src/parseLocale.ts"] = "export {};"
	writeAll(t, root, files)
	after, created := duplicateFix(t, root, files, controllerFiles, "detectLanguage(request: Request)")
	if len(created) != 1 || created[0] != "src/detectLanguage2.ts" {
		t.Fatalf("created %v", created)
	}
	if !strings.HasPrefix(after[created[0]], header) {
		t.Errorf("the helper lost the header: %q", after[created[0]])
	}
	if !strings.Contains(after["src/orders/orders.controller.ts"], "from '../detectLanguage2';") {
		t.Errorf("orders = %q", after["src/orders/orders.controller.ts"])
	}
}

// The fixes are built at the same time, but a new module is named after those of the findings before it.
func TestModulesOfOneRunGetNamesInFindingOrder(t *testing.T) {
	root := t.TempDir()
	files := languageProject("", "\n")
	files["src/parseLocale.ts"] = "export {};"
	second := map[string]string{}
	for _, name := range controllerFiles {
		copied := strings.Replace(name, ".controller.ts", ".gateway.ts", 1)
		second[copied] = strings.Replace(files[name], "return 'en'", "return 'ar'", 1)
	}
	var gateways []string
	for _, name := range controllerFiles {
		gateways = append(gateways, strings.Replace(name, ".controller.ts", ".gateway.ts", 1))
	}
	writeAll(t, root, files)
	writeAll(t, root, second)
	const marker = "detectLanguage(request: Request)"
	for range 5 {
		findings := []*jsv.Object{duplicateFinding(files, controllerFiles, marker), duplicateFinding(second, gateways, marker)}
		paths := winrecording.HostFlavor()
		Attach(findings, newDiskLoader(root), Options{Project: diskProject{root: root}, Paths: &paths, FS: osvfs.FS()})
		for index, want := range []string{"src/detectLanguage.ts", "src/detectLanguage2.ts"} {
			if _, created := fixedFiles(findings[index]); len(created) != 1 || created[0] != want {
				t.Fatalf("finding %d created %v, want %s", index, created, want)
			}
		}
	}
}

func TestExistingHelperRequiresANamedExport(t *testing.T) {
	for _, example := range []struct {
		declaration string
		reuse       bool
	}{
		{"export async function", true},
		{"export /* shared */ async function", true},
		{"export default async function", false},
		{"export function", false},
	} {
		t.Run(example.declaration, func(t *testing.T) {
			root := t.TempDir()
			files := languageProject("", "\n")
			for _, name := range controllerFiles {
				files[name] = strings.Replace(files[name], "private detectLanguage(request: Request): string",
					"private async detectLanguage(request: Request)", 1)
				files[name] = strings.Replace(files[name], "greet(request: Request): string { return 'hello:' + this.",
					"async greet(request: Request): Promise<string> { return 'hello:' + await this.", 1)
			}
			helper := strings.Replace(exportedHelper("en"), "export function", example.declaration, 1)
			files["src/language-of.ts"] = strings.Replace(helper, "): string", ")", 1)
			writeAll(t, root, files)
			after, created := duplicateFix(t, root, files, controllerFiles, "detectLanguage(request: Request)")
			reused := strings.Contains(after[controllerFiles[0]], "import { languageOf } from '../language-of';")
			if reused != example.reuse || (len(created) == 0) != example.reuse {
				t.Errorf("reused = %v, created = %v, want reuse = %v", reused, created, example.reuse)
			}
		})
	}
}

func TestExistingHelperIsReadInItsEncodingAndKeptInsideTheProject(t *testing.T) {
	root := t.TempDir()
	files := languageProject("", "\n")
	writeAll(t, root, files)
	encoded := func(order func(uint16) [2]byte) string {
		var bytes []byte
		for _, unit := range utf16.Encode([]rune("\uFEFF" + exportedHelper("en"))) {
			pair := order(unit)
			bytes = append(bytes, pair[:]...)
		}
		return string(bytes)
	}
	writeAll(t, root, map[string]string{"src/language-of.ts": exportedHelper("en")})
	reused, newFiles := duplicateFix(t, root, files, controllerFiles, "detectLanguage(request: Request)")
	orders := reused["src/orders/orders.controller.ts"]
	if len(newFiles) != 0 || !strings.Contains(orders, "import { languageOf } from '../language-of';") ||
		!strings.Contains(orders, "languageOf(request)") {
		t.Errorf("the exported function was copied: created %v, orders %q", newFiles, orders)
	}
	createdWith := func(extra map[string]string) []string {
		writeAll(t, root, extra)
		after, created := duplicateFix(t, root, files, controllerFiles, "detectLanguage(request: Request)")
		if after == nil {
			t.Fatal("no fix")
		}
		return created
	}
	for name, order := range map[string]func(uint16) [2]byte{
		"little endian": func(unit uint16) [2]byte { return [2]byte{byte(unit), byte(unit >> 8)} },
		"big endian":    func(unit uint16) [2]byte { return [2]byte{byte(unit >> 8), byte(unit)} },
	} {
		if created := createdWith(map[string]string{"src/language-of.ts": encoded(order)}); len(created) != 0 {
			t.Errorf("%s helper was not reused: created %v", name, created)
		}
	}
	outside := strings.ReplaceAll(exportedHelper("en"), "from './", "from './src/")
	created := createdWith(map[string]string{
		"src/language-of.ts": exportedHelper("ar"), "src/tsconfig.json": "{}", "language-of.ts": outside,
	})
	if len(created) != 1 {
		t.Errorf("a helper of another project was imported: created %v", created)
	}
}

func TestSharedSiblingHelperIsWithheldWhenItsFileNameIsTaken(t *testing.T) {
	dto := "import { IsString } from 'class-validator';\nimport { Entry } from './entry';\n\n" +
		"// Parses a JSON-encoded form field.\nfunction parseJsonArray(value: unknown): unknown {\n" +
		"  if (typeof value !== 'string') return value;\n  return JSON.parse(value);\n}\n\n" +
		"export class Dto {\n  entries = parseJsonArray(Entry.raw);\n  check = IsString;\n}\n"
	for _, taken := range []bool{false, true} {
		root := t.TempDir()
		files := map[string]string{"dto/create.dto.ts": dto, "dto/update.dto.ts": dto, "dto/entry.ts": "export const Entry = { raw: \"[]\" };\n"}
		if taken {
			files["dto/parse-json-array.ts"] = ""
		}
		writeAll(t, root, files)
		after, created := duplicateFix(t, root, files, []string{"dto/create.dto.ts", "dto/update.dto.ts"}, "function parseJsonArray")
		if taken && after != nil {
			t.Errorf("a fix was offered over dto/parse-json-array.ts: %v", after)
		}
		if !taken && (len(created) != 1 || created[0] != "dto/parse-json-array.ts") {
			t.Errorf("created %v", created)
		}
	}
}

// A length check may only become optional chaining when the value cannot be false.
func TestLengthGuardsKeepTruthinessForFalse(t *testing.T) {
	for _, guard := range []struct {
		other   string
		chained bool
	}{{"undefined", true}, {"false", false}} {
		source := "function visit(items: string[] | " + guard.other + ") {\n  if (items && items.length > 0) {\n" +
			"    console.log(items);\n  }\n}"
		file := helperFile("visit.ts", source)
		statement := file.Source.Statements.Nodes[0].Body().Statements()[0]
		edits := newRun(nil, Options{}).nestingEdits(statement.AsIfStatement().ThenStatement)
		if len(edits) == 0 || strings.Contains(edits[0].NewText, "items?.length") != guard.chained {
			t.Errorf("%s: edits %v", guard.other, edits)
		}
	}
}

func TestSiblingHelperNameFollowsItsNeighboursAndNeverCollides(t *testing.T) {
	module := "import { initialize } from './bootstrap';\n\n// Handle an optional JSON field from a form.\n" +
		"function parseItems(value: unknown): unknown {\n" +
		"  if (value === undefined || value === null || value === '') return undefined;\n" +
		"  if (Array.isArray(value)) return value;\n  return value;\n}\n\n" +
		"initialize();\nexport const transform = (input: unknown) => parseItems(input);\n"
	for _, test := range []struct {
		neighbours []string
		created    string
	}{
		{nil, "parse-items.ts"},
		{[]string{"parse-items.js"}, ""},
		{[]string{"parseAccount.ts", "parseProfile.ts"}, "parseItems.ts"},
		{[]string{"parseAccount.ts", "parseProfile.ts", "PARSEITEMS.js"}, ""},
	} {
		root := t.TempDir()
		files := map[string]string{"create.ts": module, "update.ts": module}
		for _, name := range test.neighbours {
			files[name] = "export {};"
		}
		writeAll(t, root, files)
		_, created := duplicateFix(t, root, files, []string{"create.ts", "update.ts"}, "function parseItems")
		if got := strings.Join(created, ","); got != test.created {
			t.Errorf("beside %v: created %q, want %q", test.neighbours, got, test.created)
		}
	}
}
