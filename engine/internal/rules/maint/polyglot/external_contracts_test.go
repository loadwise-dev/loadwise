package polyglot

import (
	"strings"
	"testing"
)

func TestSignaturesDecidedOutsideTheFunction(t *testing.T) {
	const six = "(a int, b int, c int, d int, e int, f int)"
	for _, sample := range []struct {
		name, extension, source, want string
	}{
		{"provider", ".java", "class M {\n\t@Provides\n\t@Singleton\n\tPost provide" + six + " { return new Post(a); }\n}\n", injectedMethodReason},
		{"bean with arguments", ".java", "class M {\n\t@Bean(name = \"post\") Post provide" + six + " { return new Post(a); }\n}\n", injectedMethodReason},
		{"provider also called", ".java", "class M {\n\t@Bean\n\tPost provide" + six + " { return new Post(a); }\n\tPost again() { return provide(1, 2, 3, 4, 5, 6); }\n}\n", ""},
		{"annotation in a comment", ".java", "class M {\n\t// @Provides is not used here\n\tPost provide" + six + " { return new Post(a); }\n}\n", ""},
		{"producer", ".java", "import javax.enterprise.inject.Produces;\nclass M {\n\t@Produces\n\tPost provide" + six + " { return new Post(a); }\n}\n", injectedMethodReason},
		{"media type", ".java", "import javax.ws.rs.Produces;\nclass M {\n\t@Produces(\"text/plain\")\n\tPost provide" + six + " { return new Post(a); }\n}\n", ""},
		{"Java comment copied onto an overload", ".java", "class M extends B {\n\t/** {@inheritDoc} */\n\tpublic void save" + six + " { use(a); }\n}\n", ""},
		{"method after an injected field", ".java", "class M {\n\t@Inject Store store;\n\n\tpublic void save" + six + " { use(a); }\n}\n", ""},
		{"method after a provider on one line", ".java", "class M {\n\t@Bean Store store() { return new Store(); }\n\n\tpublic void save" + six + " { use(a); }\n}\n", ""},
		{"method after a produced field", ".java", "import javax.enterprise.inject.Produces;\nclass M {\n\t@Produces Store store;\n\n\tpublic void save" + six + " { use(a); }\n}\n", ""},
		{"bean with a condition", ".java", "class M {\n\t@Bean\n\t@Conditional(value = \"x\", having = FALSE)\n\tpublic Post provide" + six + " { return new Post(a); }\n}\n", injectedMethodReason},
		{"own Java method", ".java", "class M {\n\t/** Saves. */\n\tpublic void save" + six + " { use(a); }\n}\n", ""},
		{"C# member of an interface the project can change", ".cs", "class M : IStore {\n\t/// <inheritdoc />\n\tpublic void Save" + six + " { Use(a); }\n}\n", ""},
		{"empty Go stub", ".go", "package a\n\nfunc Start" + six + " {\n\t// Paid feature.\n}\n", emptyGoFunctionReason},
		{"Go stub with fixed results", ".go", "package a\n\nfunc (s Store) Open" + six + " (*Handle, error) {\n\treturn nil, errors.New(\"not supported\")\n}\n", emptyGoFunctionReason},
		{"Go function that passes its values on", ".go", "package a\n\nfunc Open" + six + " (*Handle, error) {\n\treturn nil, check(a)\n}\n", ""},
		{"Go function that builds a service", ".go", "package a\n\nfunc Open" + six + " *Handle {\n\treturn handle.New()\n}\n", ""},
		{"Go function with work", ".go", "package a\n\nfunc Start" + six + " {\n\trun(a)\n}\n", ""},
		{"Frappe list", ".py", "import frappe\n\ndef get_list(doctype, txt, filters, limit_start, limit_page_length=20, order_by=None):\n\treturn []\n", frappeCallbackReason},
		{"Frappe link query", ".py", "from frappe import _\n\ndef query(doctype, txt, searchfield, start, page_len, filters):\n\treturn []\n", frappeCallbackReason},
		{"Frappe list with parameters of its own", ".py", "import frappe\n\ndef get_list(doctype, txt, filters, limit_start, limit_page_length=20, fields=None, parent=None):\n\treturn []\n", ""},
		{"same names without Frappe", ".py", "def query(doctype, txt, searchfield, start, page_len, filters):\n\treturn []\n", ""},
		{"other Frappe function", ".py", "import frappe\n\ndef make(doctype, name, owner, company, date, amount):\n\treturn []\n", ""},
	} {
		open := strings.Index(sample.source, "(a int")
		if sample.extension == ".py" {
			open = strings.Index(sample.source, "(doctype")
		}
		s := &scan{request: Request{Root: t.TempDir()}}
		if got := s.dictatedParameters("a/m"+sample.extension, sample.extension, sample.source[:open], sample.source[open:]); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.name, got, sample.want)
		}
	}
}
