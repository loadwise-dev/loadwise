package authorship

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func groupReasonFor(project map[string]string, sites ...site) string {
	disk := make(map[string]string)
	inventory := []string{}
	for name, text := range project {
		disk["/shop/"+name] = text
		inventory = append(inventory, name)
	}
	return NewJudge(vfstest.FromMap(disk, true), "/shop", func() []string { return inventory }).duplicateReason(sites)
}

const totalCode = "export function total(items) {\n  return items.length;\n}\n"

func TestDuplicatesWithOneSourceOfTruth(t *testing.T) {
	generated := "// This file was automatically generated from files in src/ directory.\n" + totalCode
	for _, test := range []struct {
		name, want string
		project    map[string]string
		files      []string
	}{
		{"build output and its source", soleSourceReason, map[string]string{"js/shop.js": generated, "src/total.js": totalCode}, []string{"js/shop.js", "src/total.js"}},
		{"two builds", groupReason, map[string]string{"js/shop.js": generated, "es/shop.js": generated}, []string{"es/shop.js", "js/shop.js"}},
		{"build output and two sources", "", map[string]string{"js/shop.js": generated, "src/total.js": totalCode, "src/sum.js": totalCode}, []string{"js/shop.js", "src/sum.js", "src/total.js"}},
		{"copy kept equal in a vendor folder", soleSourceReason, map[string]string{"src/deck/size.ts": totalCode, "skills/vendor/deck/size.ts": totalCode}, []string{"skills/vendor/deck/size.ts", "src/deck/size.ts"}},
		{"changed file in a folder named vendor", "", map[string]string{"src/deck/size.ts": totalCode, "src/vendor/size.ts": totalCode + "x();"}, []string{"src/deck/size.ts", "src/vendor/size.ts"}},
		{"package of a generated application", "", map[string]string{"src/main/java/com/example/cart/Total.java": "x", "src/main/java/com/example/order/Total.java": "y"}, []string{"src/main/java/com/example/cart/Total.java", "src/main/java/com/example/order/Total.java"}},
		{"package without a source root", "", map[string]string{"app/com/example/Cart.kt": "x", "app/com/example/Order.kt": "y"}, []string{"app/com/example/Cart.kt", "app/com/example/Order.kt"}},
		{"package of an Android application", "", map[string]string{"app/src/main/java/example/Cart.java": "x", "app/src/main/java/example/Order.java": "y"}, []string{"app/src/main/java/example/Cart.java", "app/src/main/java/example/Order.java"}},
		{"example application with a package path", exampleReason, map[string]string{"examples/cart/src/main/java/com/shop/Total.java": "x", "src/main/java/com/shop/Total.java": "y"}, []string{"examples/cart/src/main/java/com/shop/Total.java", "src/main/java/com/shop/Total.java"}},
		{"example of the source", exampleReason, map[string]string{"examples/cart.py": "x = 1", "shop/cart.py": "y = 1"}, []string{"examples/cart.py", "shop/cart.py"}},
	} {
		sites := []site{}
		for _, file := range test.files {
			sites = append(sites, site{file, 1})
		}
		if reason := groupReasonFor(test.project, sites...); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestDuplicateInstallBoundariesFollowPackageGlobs(t *testing.T) {
	const first = "apps/cart/total.ts"
	const second = "apps/order/total.ts"
	for _, sample := range []struct{ name, manifest, want string }{
		{"inline list", "packages: ['apps/*']", ""},
		{"unrelated list", "onlyBuiltDependencies:\n  - 'apps/*'", separateReason},
		{"other list after packages", "packages:\n  - 'lib/*'\nignoredBuiltDependencies:\n  - 'apps/*'", separateReason},
		{"excluded member", "packages:\n  - 'apps/*'\n  - '!./apps/cart/'", separateReason},
		{"member reintroduced", "packages: ['apps/*', '!apps/cart', 'apps/cart']", ""},
		{"broken list", "packages: [", separateReason},
	} {
		project := map[string]string{
			"pnpm-workspace.yaml":    sample.manifest,
			"apps/cart/package.json": `{"name":"cart"}`, "apps/cart/yarn.lock": "{}",
			"apps/order/package.json": `{"name":"order"}`, "apps/order/yarn.lock": "{}",
			first: totalCode, second: totalCode,
		}
		if got := groupReasonFor(project, site{first, 1}, site{second, 1}); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.name, got, sample.want)
		}
	}
}

func TestDuplicatesAcrossInstalls(t *testing.T) {
	const lock = "{}"
	for _, test := range []struct {
		name, want    string
		first, second string
		project       map[string]string
	}{
		{"applications with their own lock files", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin"}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store"}`, "store/yarn.lock": lock}},
		{"applications that carry one name", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin"}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"admin"}`, "store/yarn.lock": lock}},
		{"packages of one workspace", "", "packages/cart/total.ts", "packages/order/total.ts",
			map[string]string{"yarn.lock": lock, "packages/cart/package.json": `{"name":"cart"}`, "packages/order/package.json": `{"name":"order"}`}},
		{"workspace members with outdated lock files", "", "packages/cart/total.ts", "packages/order/total.ts",
			map[string]string{"package.json": `{"workspaces":["packages/*"]}`, "packages/cart/package.json": `{"name":"cart"}`, "packages/cart/yarn.lock": lock, "packages/order/package.json": `{"name":"order"}`, "packages/order/yarn.lock": lock}},
		{"one package depends on the other", "", "cart/total.ts", "cart-ui/total.ts",
			map[string]string{"cart/package.json": `{"name":"cart"}`, "cart/yarn.lock": lock, "cart-ui/package.json": `{"name":"cart-ui","peerDependencies":{"cart":"*"}}`, "cart-ui/yarn.lock": lock}},
		{"one name is part of the other", separateReason, "cart/total.ts", "cart-ui/total.ts",
			map[string]string{"cart/package.json": `{"name":"cart"}`, "cart/yarn.lock": lock, "cart-ui/package.json": `{"name":"cart-ui"}`, "cart-ui/yarn.lock": lock}},
		{"script named like the other", separateReason, "web/total.ts", "mobile/total.ts",
			map[string]string{"web/package.json": `{"name":"web"}`, "web/yarn.lock": lock, "mobile/package.json": `{"name":"shop","scripts":{"web":"start"}}`, "mobile/yarn.lock": lock}},
		{"folder that the applications share", "", "client/src/total.ts", "shared/total.ts",
			map[string]string{"package.json": `{"name":"shop"}`, "yarn.lock": lock, "client/package.json": `{"name":"client"}`, "client/yarn.lock": lock}},
		{"no manifests", "", "admin/total.js", "store/total.js", map[string]string{}},
		{"starter that people copy", separateReason, "templates/basic/total.ts", "src/total.ts",
			map[string]string{"yarn.lock": lock, "package.json": `{"name":"create-shop"}`, "templates/basic/package.json": `{"name":"my-shop"}`}},
		{"workspace package named templates", "", "packages/api/total.ts", "packages/templates/total.ts",
			map[string]string{"yarn.lock": lock, "package.json": `{"name":"shop","workspaces":["packages/*"]}`, "packages/api/package.json": `{"name":"@a/api","dependencies":{"@a/templates":"workspace:*"}}`, "packages/templates/package.json": `{"name":"@a/templates"}`}},
		{"package named templates that another one uses", "", "api/total.ts", "templates/total.ts",
			map[string]string{"yarn.lock": lock, "api/package.json": `{"name":"@a/api","dependencies":{"@a/templates":"1.0.0"}}`, "templates/package.json": `{"name":"@a/templates"}`}},
		{"package made from a template with its name", separateReason, "sdk/total.ts", "tools/template/total.ts",
			map[string]string{"yarn.lock": lock, "cli/package.json": `{"name":"cli","dependencies":{"@a/sdk":"1.0.0"}}`, "sdk/package.json": `{"name":"@a/sdk"}`, "tools/template/package.json": `{"name":"@a/sdk"}`}},
		{"application that installs the folder of the other", "", "web/total.ts", "common/total.ts",
			map[string]string{"web/package.json": `{"name":"web","dependencies":{"shared":"file:../common"}}`, "web/yarn.lock": lock, "common/package.json": `{"name":"kit"}`, "common/yarn.lock": lock}},
		{"application that installs a folder without a name", "", "web/total.ts", "common/total.ts",
			map[string]string{"web/package.json": `{"name":"web","dependencies":{"shared":"file:../common"}}`, "web/yarn.lock": lock, "common/package.json": `{}`, "common/yarn.lock": lock}},
		{"plugins that use the files around them", "", "plugins/a/test.js", "plugins/b/test.js",
			map[string]string{"plugins/a/package.json": `{}`, "plugins/a/yarn.lock": lock, "plugins/a/test.js": "require('../../test/utils')", "plugins/b/package.json": `{}`, "plugins/b/yarn.lock": lock}},
		{"applications that install one local folder", "", "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"file:../kit"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"@shop/kit":"link:../kit/"}}`, "store/yarn.lock": lock, "kit/package.json": `{"name":"kit"}`}},
		{"applications that install one workspace package", "", "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"workspace:*"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"workspace:^"}}`, "store/yarn.lock": lock}},
		{"applications that install one published package", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"^1.0.0"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"^1.0.0"}}`, "store/yarn.lock": lock}},
		{"applications that install the published version of a package developed here", "", "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"^1.0.0"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"^1.2.0"}}`, "store/yarn.lock": lock, "packages/kit/package.json": `{"name":"kit"}`}},
		{"template that installs a package developed here", separateReason, "packages/store-template/total.ts", "packages/store/total.ts",
			map[string]string{"packages/store-template/package.json": `{"name":"store-template","dependencies":{"kit":"^1.0.0"}}`, "packages/store-template/yarn.lock": lock, "packages/store/package.json": `{"name":"store","dependencies":{"kit":"^1.0.0"}}`, "packages/store/yarn.lock": lock, "packages/kit/package.json": `{"name":"kit"}`}},
		{"applications built with a tool developed here", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","devDependencies":{"lint-rules":"^1.0.0"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","devDependencies":{"lint-rules":"^1.0.0"}}`, "store/yarn.lock": lock, "packages/rules/package.json": `{"name":"lint-rules"}`}},
		{"applications that install a library with a copy here", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"^1.0.0"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"^1.0.0"}}`, "store/yarn.lock": lock, "vendor/kit/package.json": `{"name":"kit"}`}},
		{"applications that install a library with a stub in the tests", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"^1.0.0"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"^1.0.0"}}`, "store/yarn.lock": lock, "tests/fixtures/kit/package.json": `{"name":"kit"}`}},
		{"applications that install a library with a private namesake here", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"^1.0.0"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"^1.0.0"}}`, "store/yarn.lock": lock, "services/kit/package.json": `{"name":"kit","private":true}`}},
		{"applications that install a package with two folders of its name", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"^1.0.0"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"^1.0.0"}}`, "store/yarn.lock": lock, "admin/kit/package.json": `{"name":"kit"}`, "store/kit/package.json": `{"name":"kit"}`}},
		{"test applications that install a package developed here", separateReason, "e2e/admin/total.ts", "e2e/store/total.ts",
			map[string]string{"e2e/admin/package.json": `{"name":"admin","dependencies":{"kit":"^1.0.0"}}`, "e2e/admin/yarn.lock": lock, "e2e/store/package.json": `{"name":"store","dependencies":{"kit":"^1.0.0"}}`, "e2e/store/yarn.lock": lock, "packages/kit/package.json": `{"name":"kit"}`}},
		{"applications that install one archive", separateReason, "admin/src/total.ts", "store/src/total.ts",
			map[string]string{"admin/package.json": `{"name":"admin","dependencies":{"kit":"file:../kit.tgz"}}`, "admin/yarn.lock": lock, "store/package.json": `{"name":"store","dependencies":{"kit":"file:../kit.tgz"}}`, "store/yarn.lock": lock, "kit.tgz": "x"}},
		{"Go modules that replace one package with a local folder", "", "feed/total.go", "beacon/total.go",
			map[string]string{"feed/go.mod": "module shop.example/feed\nreplace shop.example/kit => ../kit\n", "beacon/go.mod": "module shop.example/beacon\nreplace (\n\tshop.example/kit v1.0.0 => ../kit\n)\n", "kit/go.mod": "module shop.example/kit\n"}},
		{"Go modules with a disabled replacement", separateReason, "feed/total.go", "beacon/total.go",
			map[string]string{"feed/go.mod": "module shop.example/feed\n// replace shop.example/kit => ../kit\n", "beacon/go.mod": "module shop.example/beacon\nreplace shop.example/kit => ../kit\n", "kit/go.mod": "module shop.example/kit\n"}},
		{"Go modules", separateReason, "feed/total.go", "beacon/total.go",
			map[string]string{"feed/go.mod": "module shop.example/feed\n", "beacon/go.mod": "module shop.example/beacon\n"}},
		{"Go module that requires the other", "", "engine/total.go", "cmd/total.go",
			map[string]string{"go.mod": "module shop.example/shop\nrequire shop.example/shop/engine v0.0.0\n", "engine/go.mod": "module shop.example/shop/engine\n"}},
		{"Maven modules of one build", "", "cart/src/Total.java", "order/src/Total.java",
			map[string]string{"pom.xml": "<modules/>", "cart/pom.xml": "<project/>", "order/pom.xml": "<project/>"}},
		{"Python services", separateReason, "search/total.py", "api/total.py",
			map[string]string{"search/requirements.txt": "flask", "api/requirements.txt": "flask"}},
		{"tests with their own requirements", "", "api/total.py", "api/tests/total.py",
			map[string]string{"api/requirements.txt": "flask", "api/tests/requirements.txt": "pytest"}},
	} {
		if reason := groupReasonFor(test.project, site{test.first, 1}, site{test.second, 1}); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
	apart := map[string]string{"admin/package.json": "{}", "admin/yarn.lock": lock, "store/package.json": "{}", "store/yarn.lock": lock}
	if reason := groupReasonFor(apart, site{"admin/a.ts", 1}, site{"admin/b.ts", 1}, site{"store/a.ts", 1}); reason != "" {
		t.Errorf("two copies in one application: got %q", reason)
	}
}

func TestDocumentedCopies(t *testing.T) {
	for comment, want := range map[string]string{
		"// Duplicated byte-for-byte in cart and order, which share no runtime module.": deliberateReason,
		"// This is a copy of the order helper, to avoid a dependency on that package.": deliberateReason,
		"// Intentionally duplicated here.":                                             deliberateReason,
		"// Keep in sync with total() in order.":                                        "",
		"// Returns a copy of the list.":                                                "",
		"// Mirrors the order page.":                                                    "",
	} {
		project := map[string]string{"src/a.ts": "import x from 'x';\n\nx();\n" + comment + "\n" + totalCode, "src/b.ts": totalCode}
		if reason := groupReasonFor(project, site{"src/a.ts", 5}, site{"src/b.ts", 1}); reason != want {
			t.Errorf("%s: got %q", comment, reason)
		}
	}
}

func TestDuplicatesOnUnrelatedTypes(t *testing.T) {
	const body = "public class Check {\n  static boolean allows(final Authorizer authorizer) {\n    if (authorizer == null) {\n      return false;\n    }\n    return authorizer.open();\n  }\n}\n"
	source := func(folder, imported string) string { return "package " + folder + ";\n\n" + imported + "\n\n" + body }
	for _, test := range []struct{ name, first, second, want string }{
		{"different packages", "import shop.cart.Authorizer;", "import shop.order.Authorizer;", typesReason},
		{"one package", "import shop.cart.Authorizer;", "import shop.cart.Authorizer;", ""},
		{"wildcard import", "import shop.cart.Authorizer;", "import shop.cart.*;", ""},
	} {
		project := map[string]string{"cart/Check.java": source("cart", test.first), "order/Check.java": source("order", test.second)}
		if reason := groupReasonFor(project, site{"cart/Check.java", 7}, site{"order/Check.java", 7}); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestDuplicatesThatCallDifferentHelpers(t *testing.T) {
	source := func(folder, imported, body string) string {
		return "package " + folder + ";\n\nimport " + imported + ";\n\nclass " + folder + " {\n  String clean(String name) {\n" + body + "  }\n}\n"
	}
	for body, want := range map[string]string{
		"    return StringUtils.trim(name);\n":                                 "",
		"    Cleaner cleaner = Cleaner.of(name);\n    return cleaner.run();\n": typesReason,
	} {
		helper := "StringUtils"
		if want != "" {
			helper = "Cleaner"
		}
		project := map[string]string{"cart/A.java": source("cart", "org.lang."+helper, body), "order/B.java": source("order", "org.lang3."+helper, body)}
		if reason := groupReasonFor(project, site{"cart/A.java", 6}, site{"order/B.java", 6}); reason != want {
			t.Errorf("%s: got %q", helper, reason)
		}
	}
}

func TestDuplicatesWithDifferentParameters(t *testing.T) {
	const body = " {\n    if (context == null) {\n      return null;\n    }\n    return super.visit(context);\n  }\n}\n"
	for _, test := range []struct{ name, first, second, want string }{
		{"different types", "Void visit(CartParser.Item context)", "Void visit(OrderParser.Item context)", typesReason},
		{"one type", "Void visit(@Nullable(since = 2) final Item context)", "Void enter(@Nullable(since = 2) final Item context)", ""},
		{"comment that looks like a signature", "// Reads (Text) or an object ({}).\n  Void visit(Item context)", "Void visit(Item context)", ""},
		{"annotation on one side", "Void visit(@Nullable Item context)", "Void visit(Item context)", ""},
		{"annotations from two packages", "Void visit(@Nullable String context)", "Void visit(@javax.annotation.Nullable String context)", ""},
		{"collection types", "Void visit(List<Item> context)", "Void visit(Collection<Item> context)", ""},
		{"platform types", "Void visit(String context)", "Void visit(Integer context)", ""},
		{"platform types without a common parent", "Void visit(IntConsumer context)", "Void visit(DoubleConsumer context)", typesReason},
		{"two exceptions", "Void visit(IOException context)", "Void visit(SQLException context)", ""},
		{"lists of different types", "Void visit(List<Cart> context)", "Void visit(List<Order> context)", typesReason},
		{"type parameters", "<T> Void visit(List<T> context)", "<E> Void visit(List<E> context)", ""},
		{"value from a field", "Void visit()", "Void visit(Item context)", ""},
	} {
		project := map[string]string{"cart/A.java": "class A {\n  " + test.first + body, "order/B.java": "class B {\n  " + test.second + body}
		if reason := groupReasonFor(project, site{"cart/A.java", 2 + strings.Count(test.first, "\n")}, site{"order/B.java", 2}); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
	overloads := map[string]string{"A.java": "class A {\n  Void visit(Cart context)" + strings.TrimSuffix(body, "}\n") + "  Void visit(Order context)" + body}
	if reason := groupReasonFor(overloads, site{"A.java", 2}, site{"A.java", 8}); reason != "" {
		t.Errorf("overloads: got %q", reason)
	}
}

// Each scanner keeps the other places of a group in its own form.
func TestDuplicateGroupsFromEveryScanner(t *testing.T) {
	const generated = "# This file is generated by the client tool.\n"
	files := vfstest.FromMap(map[string]string{"/shop/a.py": "x = 1", "/shop/b.py": "y = 1", "/shop/gen.py": generated}, true)
	forms := map[string]func(file string) any{
		"objects":          func(file string) any { return []any{rule.NewObject().Set("file", file).Set("line", 1)} },
		"typed objects":    func(file string) any { return []*rule.Object{rule.NewObject().Set("file", file).Set("line", 1)} },
		"nested findings":  func(file string) any { return []any{rule.NewFinding(file, 1, 1, "", "")} },
		"polyglot related": func(file string) any { return []*rule.Finding{rule.NewFinding(file, 1, 1, "", "")} },
	}
	for name, form := range forms {
		for other, want := range map[string]string{"b.py": "", "gen.py": soleSourceReason} {
			finding := rule.NewFinding("a.py", 1, 1, duplicateRule, "")
			finding.Set("related", form(other))
			judge := NewJudge(files, "/shop", func() []string { return []string{"a.py", "b.py", "gen.py"} })
			judge.Contextualize([]*rule.Finding{finding}, 1)
			if reason := finding.String("contextualReason"); reason != want {
				t.Errorf("%s with %s: got %q", name, other, reason)
			}
		}
	}
}

// countingFiles counts how often each file is read.
type countingFiles struct {
	vfs.FS
	reads map[string]int
}

func (files countingFiles) ReadFile(name string) (string, bool) {
	files.reads[name]++
	return files.FS.ReadFile(name)
}

func TestLargeGroupsReadEachFileOnce(t *testing.T) {
	const members = 3 * maxRecentFiles
	disk, sites := make(map[string]string), []site{}
	for index := range members {
		folder := fmt.Sprintf("app%d", index)
		disk["/shop/"+folder+"/package.json"] = fmt.Sprintf(`{"name":"app%d"}`, index)
		disk["/shop/"+folder+"/yarn.lock"] = "{}"
		disk["/shop/"+folder+"/total.ts"] = totalCode
		disk["/shop/"+folder+"/vendor/total.ts"] = totalCode + "x();"
		sites = append(sites, site{folder + "/total.ts", 1}, site{folder + "/vendor/total.ts", 1})
	}
	files := countingFiles{vfstest.FromMap(disk, true), make(map[string]int)}
	judge := NewJudge(files, "/shop", func() []string { return nil })
	if reason := judge.duplicateReason(sites); reason != "" {
		t.Errorf("group with two files in each application: got %q", reason)
	}
	apart := slices.DeleteFunc(slices.Clone(sites), func(place site) bool { return vendorPath.MatchString(place.file) })
	clear(files.reads)
	for range 2 {
		if judge.canShare(apart) {
			t.Error("separate applications: got a shared install")
		}
	}
	judge.vendoredTwins(sites)
	for name, reads := range files.reads {
		// The search for vendored twins and the search for imports each read a source once.
		if limit := 2; reads > limit {
			t.Errorf("%s: read %d times", name, reads)
		}
	}
}
