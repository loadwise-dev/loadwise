package polyglot

import (
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoSourceParameterPositions(t *testing.T) {
	source := newGoSource("package web\nfunc retry(int, fn func()) { fn() }\nfunc unnamed(int, func()) {}")
	declarations := goNodes[*ast.FuncDecl](source)
	if len(declarations) != 2 || parameterNameAt(declarations[0], 0) != "int" ||
		parameterNameAt(declarations[0], 1) != "fn" || parameterNameAt(declarations[1], 1) != "" {
		t.Fatal("expected grouped names in retry and no parameter names in unnamed")
	}
	if goNodes[*ast.FuncDecl](source)[0] != declarations[0] {
		t.Fatal("reparsed a package file while checking another candidate")
	}
}

func TestGoHandlerOnlyPassedAsValue(t *testing.T) {
	const handler = "package web\n\nfunc putBranch(a, b, c, d, e, f int) int { return a }\n"
	for _, sample := range []struct {
		name, sibling string
		want          string
	}{
		{"registered", "package web\n\nfunc routes() {\n\trouter.Put(\"/branch\", bind(), putBranch)\n}\n", registeredHandlerReason},
		{"registered on its own line", "package web\n\nvar table = []any{\n\tputBranch,\n}\n", registeredHandlerReason},
		{"kept in a variable", "package web\n\nfunc routes() {\n\tput := remotePut\n\tif local {\n\t\tput = putBranch\n\t}\n\tput(1, 2, 3, 4, 5, 6)\n}\n", ""},
		{"registered and called", "package web\n\nfunc routes() {\n\trouter.Put(putBranch)\n\tputBranch(1, 2, 3, 4, 5, 6)\n}\n", ""},
		{"given to a function that calls it", "package web\n\nfunc routes() {\n\tretry(3, putBranch)\n}\n\nfunc retry(times int, put func(a, b, c, d, e, f int) int) {\n\tput(1, 2, 3, 4, 5, 6)\n}\n", ""},
		{"given to a method that calls it", "package web\n\nfunc routes() {\n\tpool.retry(putBranch)\n}\n\nfunc (p *Pool) retry(put handler) {\n\tgo func() { put(1, 2, 3, 4, 5, 6) }()\n}\n", ""},
		{"given to a function that registers it", "package web\n\nfunc routes() {\n\tregister(putBranch)\n}\n\nfunc register(put handler) {\n\trouter.Put(put)\n}\n", registeredHandlerReason},
		{"given to another package's function of the same name", "package web\n\nfunc routes() {\n\trouter.Retry(putBranch)\n}\n\nfunc Retry(put handler) {\n\tput(1, 2, 3, 4, 5, 6)\n}\n", registeredHandlerReason},
		{"called after a text with slashes", "package web\n\nvar table = []any{putBranch}\n\nfunc routes() {\n\tsend(\"http://x\", putBranch(1, 2, 3, 4, 5, 6))\n}\n", ""},
		{"called after a raw text", "package web\n\nvar table = []any{putBranch}\n\nfunc routes() {\n\tsend(`one \"\ntwo // `, putBranch(1, 2, 3, 4, 5, 6))\n}\n", ""},
		{"call in a comment", "package web\n\nvar table = []any{putBranch} // \"putBranch(1, 2, 3, 4, 5, 6)\"\n", registeredHandlerReason},
		{"never named", "package web\n", ""},
		{"named in a comment or string", "package web\n\n// see putBranch)\nvar name = \"putBranch\"\n", ""},
		{"method of the same name", "package web\n\nvar put = client.putBranch\n", ""},
		{"field of the same name", "package web\n\nvar options = Options{\n\tputBranch: true,\n}\n", ""},
	} {
		root := t.TempDir()
		for name, content := range map[string]string{"web/handler.go": handler, "web/routes.go": sample.sibling, "web/handler_test.go": "package web\n\nvar _ = putBranch(1, 2, 3, 4, 5, 6)\n"} {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		s := &scan{request: Request{Root: root, Files: []string{"web/handler.go", "web/routes.go", "web/handler_test.go"}}}
		if got := s.dictatedParameters("web/handler.go", ".go", "package web\n\nfunc putBranch", ""); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.name, got, sample.want)
		}
	}
}

func TestGoFunctionCalledWhereItIsStored(t *testing.T) {
	const handler = "package web\n\nfunc putBranch(a, b, c, d, e int, more ...int) int { return a }\n"
	for _, sample := range []struct {
		name, code, want string
	}{
		{"field of a table, ranged", "var commands = []command{{name: \"put\", run: putBranch}}\nfunc start() { for _, c := range commands { c.run(1, 2, 3, 4, 5, 6) } }", ""},
		{"field set later", "func start(s *server) { s.put = putBranch; s.put(1, 2, 3, 4, 5) }", ""},
		{"field read into a variable", "func start(s *server) { s.put = putBranch; if put := s.put; put != nil { put(1, 2, 3, 4, 5, 6) } }", ""},
		{"table without keys, ranged", "var commands = []command{{\"put\", putBranch}}\nfunc start() { for _, c := range commands { c.run(1, 2, 3, 4, 5, 6) } }", ""},
		{"list, indexed", "var steps = []step{putBranch}\nfunc start() { steps[0](1, 2, 3, 4, 5, 6) }", ""},
		{"map, looked up", "var steps = map[string]step{\"put\": putBranch}\nfunc start() { if run, ok := steps[name]; ok { run(1, 2, 3, 4, 5, 6) } }", ""},
		{"map, filled later", "func start(s *server) { s.steps[\"put\"] = putBranch; s.steps[name](1, 2, 3, 4, 5, 6) }", ""},
		{"field that only others call", "var route = router.Route{Handle: putBranch}\nfunc start() { router.Add(route) }", registeredHandlerReason},
		{"field of another type", "var route = router.Route{Handle: putBranch}\nfunc start() { event.Handle(1, 2) }", registeredHandlerReason},
		{"other table", "var steps = []step{putBranch}\nfunc start() { register(steps); others[0](1, 2, 3, 4, 5, 6) }", registeredHandlerReason},
		{"variable of another function", "var steps = []step{putBranch}\nfunc start() { for _, run := range steps { add(run) } }\nfunc other(run step) { run(1, 2, 3, 4, 5, 6) }", registeredHandlerReason},
		{"values without variables", "var steps = []step{putBranch}\nvar one = 1, 2\nfunc start() { one = 1, 2 }", registeredHandlerReason},
	} {
		s := &scan{goPackages: map[string][]goSource{"web": {newGoSource(handler), newGoSource("package web\n\n" + sample.code + "\n")}}}
		if got := s.dictatedParameters("web/handler.go", ".go", "package web\n\nfunc putBranch", ""); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.name, got, sample.want)
		}
	}
}

func TestRustCommandCalledInItsFile(t *testing.T) {
	s := &scan{}
	for after, want := range map[string]string{
		"(a: u8) {}\nfn start() { open(1); }":                     "",
		"<T>(a: T) {}\nfn start() { open::<u8>(1); }":             "",
		"(a: u8) {}\nfn start() { self.open(1); }":                "",
		"(a: u8) {}\nfn start() { let file = Self::open(1); }":    "",
		"(a: u8) {}\nfn start() { File::open(1); door.open(2); }": exposedCommandReason,
		"(a: u8) {}\n// Like open(1).\nfn reopen(a: u8) {}":       exposedCommandReason,
		"(a: u8) {}\nfn start() { generate_handler![open]; }":     exposedCommandReason,
		"(a: u8) {}\nmod other { fn open(a: u8) {} }":             exposedCommandReason,
	} {
		if got := s.dictatedParameters("a.rs", ".rs", "#[command]\npub fn open", after); got != want {
			t.Errorf("%s: got %q, want %q", after, got, want)
		}
	}
	if got := s.dictatedParameters("a.rs", ".rs", "#[get(\"/\")]\nfn get", "(a: u8) {}"); got != exposedCommandReason {
		t.Errorf("attribute of the same name: got %q", got)
	}
}

func TestExportedGoFunctionMayBeCalledElsewhere(t *testing.T) {
	s := &scan{goPackages: map[string][]goSource{"web": {newGoSource("package web\n\nvar table = []any{PutBranch, putBranch}\n")}}}
	if got := s.dictatedParameters("web/handler.go", ".go", "package web\n\nfunc PutBranch", ""); got != "" {
		t.Errorf("exported: got %q", got)
	}
	if got := s.dictatedParameters("web/handler.go", ".go", "package web\n\nfunc putBranch", ""); got != registeredHandlerReason {
		t.Errorf("unexported: got %q", got)
	}
}

func TestGoNameIsReadFromTheDeclarationLine(t *testing.T) {
	s := &scan{goPackages: map[string][]goSource{"web": {newGoSource("package web\n\nvar table = []any{funcFor}\n")}}}
	for before, want := range map[string]string{
		"package web\n\nfunc funcFor":                    registeredHandlerReason,
		"package web\n\nfunc other() {}\n\nvar x = func": "",
	} {
		if got := s.dictatedParameters("web/handler.go", ".go", before, ""); got != want {
			t.Errorf("%q: got %q, want %q", before, got, want)
		}
	}
}

func BenchmarkDictatedParametersInLargeFile(b *testing.B) {
	const megabyte = 1 << 20
	s := &scan{goPackages: map[string][]goSource{"web": {}}}
	before := strings.Repeat("func other() {}\n", megabyte/16) + "func putBranch"
	for b.Loop() {
		s.dictatedParameters("web/handler.go", ".go", before, "")
	}
}

func TestDictatedRustAndCSharpParameters(t *testing.T) {
	s := &scan{}
	for _, sample := range []struct{ extension, before, want string }{
		{".rs", "#[tauri::command]\npub async fn open", exposedCommandReason},
		{".rs", "#[command]\n#[allow(clippy::too_many_arguments)]\nfn open", exposedCommandReason},
		{".rs", "#[pyfunction]\nfn open", ""},
		{".rs", "#[allow(clippy::too_many_arguments)]\nfn open", ""},
		{".rs", "#[tauri::command]\nfn other() {}\n\nfn open", ""},
		{".rs", "/// Opens.\n#[actix_web::get(\"/open\")]\n// One per window.\nasync fn open", exposedCommandReason},
		{".rs", "#[unsafe(no_mangle)]\npub extern \"C\" fn open", ""},
		{".rs", "#[export_name = \"open\"]\npub extern \"C\" fn open", ""},
		{".rs", "#[fastrace::trace]\nfn open", ""},
		{".rs", "#[context(\"opening\")]\nfn open", ""},
		{".rs", "#[wasm_bindgen(js_name = open)]\npub fn open", ""},
		{".cs", "class Proxy : Base {\n    protected override void Send", overriddenMethodReason},
		{".cs", "class Proxy : Base {\n    public override void Stop() { }\n    public void Send", ""},
		{".cs", "class Proxy : Base {\n    [Obsolete(\"old\")]\n    public sealed override async Task<int>\n        Send", overriddenMethodReason},
		{".cs", "class Proxy {\n    /// <summary>Lets callers override the target.</summary>\n    public void Send", ""},
		{".cs", "class Proxy {\n    // Do not call; override it.\n    public void Send", ""},
		{".cs", "class Proxy {\n    /*\n    override this\n    */\n    public void Send", ""},
		{".cs", "class Proxy {\n    [Obsolete(\"override Post\")]\n    public void Send", ""},
		{".java", "class Proxy {\n    public void send", ""},
	} {
		if got := s.dictatedParameters("a"+sample.extension, sample.extension, sample.before, ""); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.before, got, sample.want)
		}
	}
	if isCallerSuppliedSlot(".java", &match{Text: "@Argument UUID facilityId"}) || !isCallerSuppliedSlot(".java", &match{Text: "Argument first"}) {
		t.Error("an annotated query argument is supplied by the framework")
	}
	if isCallerSuppliedSlot(".rs", &match{Text: "State(state): State<AppState>"}) || !isCallerSuppliedSlot(".rs", &match{Text: "path: &Path"}) {
		t.Error("only request extractors are supplied by the framework")
	}
}
