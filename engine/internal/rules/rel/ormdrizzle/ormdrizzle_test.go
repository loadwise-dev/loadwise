package ormdrizzle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseSource(source string) *ast.SourceFile {
	const fileName = "/drizzle.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

// expressionOf parses `source;` and returns its expression.
func expressionOf(source string) *ast.Node {
	return parseSource(source + ";").Statements.Nodes[0].Expression()
}

func TestNormalizedRemovesAllWhitespace(t *testing.T) {
	expression := expressionOf("dto . name\n\t+ 'a b'\u00a0+ other")
	if got, want := normalized(expression), "dto.name+'ab'+other"; got != want {
		t.Errorf("normalized = %q, want %q", got, want)
	}
}

func TestColumnName(t *testing.T) {
	for _, test := range []struct {
		source string
		name   string
		ok     bool
	}{
		{"'email'", "email", true},
		{"'users.email'", "email", true},
		{"'a.b.c'", "c", true},
		{"'users.'", "", false},
		{"'a b'", "", false},
		{"''", "", false},
		{"`email`", "email", true},
		{"email", "", false},
	} {
		name, ok := columnName(expressionOf(test.source))
		if name != test.name || ok != test.ok {
			t.Errorf("columnName(%s) = (%q, %v), want (%q, %v)", test.source, name, ok, test.name, test.ok)
		}
	}
}

func TestPlainNamePattern(t *testing.T) {
	for _, text := range []string{"users", "public.users", "a_1.b"} {
		if !plainName.Test(text) {
			t.Errorf("plainName must match %q", text)
		}
	}
	for _, text := range []string{"", "users\n", "a-b", "\"users\"", "ünï"} {
		if plainName.Test(text) {
			t.Errorf("plainName must not match %q", text)
		}
	}
}

func TestValueOnMiss(t *testing.T) {
	names := map[string]bool{"found": true}
	for _, test := range []struct {
		condition string
		want      triState
	}{
		{"found", triFalse},
		{"!found", triTrue},
		{"!!found", triFalse},
		{"await found", triFalse},
		{"found === null", triTrue},
		{"found == undefined", triTrue},
		{"found !== null", triFalse},
		{"0 === found", triTrue},
		{"found === 1", triUnknown},
		{"found && other", triFalse},
		{"other && found", triFalse},
		{"other && another", triUnknown},
		{"!found || other", triTrue},
		{"found || other", triUnknown},
		{"found || !found", triTrue},
		{"(found as any)", triFalse},
		{"other", triUnknown},
	} {
		if got := valueOnMiss(expressionOf(test.condition), names, nil); got != test.want {
			t.Errorf("valueOnMiss(%s) = %d, want %d", test.condition, got, test.want)
		}
	}
}

func TestProtectionPattern(t *testing.T) {
	for _, text := range []string{
		"SELECT 1 FOR UPDATE", "isolationLevel: 'Serializable'", "e.code === 'P2002'", "err.code == 23505", "ER_DUP_ENTRY",
		"error.code === 11000", "error.code === E11000", "a Unique  Constraint failed", "redis.watch(key)", "q.forUpdate()",
	} {
		if !protectionPattern.Test(text) {
			t.Errorf("protectionPattern must match %q", text)
		}
	}
	for _, text := range []string{"P20021", "1100", "redis.watcher(key)", "plain code"} {
		if protectionPattern.Test(text) {
			t.Errorf("protectionPattern must not match %q", text)
		}
	}
}

func TestCodeWithoutCommentsBlanksOnlyComments(t *testing.T) {
	source := "async function seed() {\n" +
		"  // for update: not a lock\n" +
		"  await db.run(`SELECT 1 /* kept */ FOR UPDATE`); /* serializable */\n" +
		"  const url = 'http://example.test'; // P2002\n" +
		"  call(/* inner */ 1, /* after\n newline */ 2);\n" +
		"  { /* in empty block */ }\n" +
		"}\n"
	file := parseSource(source)
	function := file.Statements.Nodes[0]
	code := codeWithoutComments(file, function)
	for _, kept := range []string{"/* kept */ FOR UPDATE", "http://example.test", "await db.run(", "call("} {
		if !strings.Contains(code, kept) {
			t.Errorf("code must keep %q:\n%s", kept, code)
		}
	}
	for _, blanked := range []string{"for update: not a lock", "serializable", "P2002", "inner", "after", "in empty block"} {
		if strings.Contains(code, blanked) {
			t.Errorf("code must blank the comment %q:\n%s", blanked, code)
		}
	}
	if protectionPattern.Test(strings.Replace(code, "/* kept */ FOR UPDATE", "kept", 1)) {
		t.Errorf("only the literal may protect the function:\n%s", code)
	}
	if !protectionPattern.Test(code) {
		t.Errorf("the literal FOR UPDATE must protect the function:\n%s", code)
	}
	// The one line break inside a block comment is blanked with the comment, as in the TypeScript.
	if strings.Count(code, "\n") != strings.Count(source[function.Pos():function.End()], "\n")-1 {
		t.Errorf("blanking must keep the line breaks outside comments:\n%s", code)
	}
}

func TestPreflightDigest(t *testing.T) {
	file := parseSource("const [row] = await db.select();\nif (row) throw new Error();\nawait db.insert(t).values({});\n")
	read, write := file.Statements.Nodes[0], file.Statements.Nodes[2]
	digest := sha256.Sum256([]byte(file.Text()[read.Pos():write.End()]))
	if got := PreflightDigest(read, write); got != hex.EncodeToString(digest[:]) {
		t.Errorf("PreflightDigest = %s", got)
	}
}

func TestExistenceCheckAndGuard(t *testing.T) {
	file := parseSource("const [row] = await db.select().from(t);\n" +
		"const [first, second] = await db.select();\n" +
		"const [...rest] = await db.select();\n" +
		"const [defaulted = 1] = await db.select();\n" +
		"const [plain] = db.select();\n" +
		"if (row) { throw new Error(); }\n" +
		"if (!row) throw new Error();\n" +
		"if (row) { throw row.id; }\n")
	statements := file.Statements.Nodes
	if check, ok := existenceCheck(statements[0]); !ok || check.binding != "row" || !ast.IsCallExpression(check.call) {
		t.Errorf("existenceCheck of a single awaited binding = %+v, %v", check, ok)
	}
	for index := 1; index <= 4; index++ {
		if _, ok := existenceCheck(statements[index]); ok {
			t.Errorf("existenceCheck must reject statement %d", index)
		}
	}
	if !throwsOnExistence(statements[5], "row", "insert") || throwsOnExistence(statements[5], "row", "delete") {
		t.Error("an insert guard is `if (row) throw`, a delete guard `if (!row) throw`")
	}
	if !throwsOnExistence(statements[6], "row", "delete") || throwsOnExistence(statements[6], "row", "insert") {
		t.Error("a delete guard is `if (!row) throw`")
	}
	if throwsOnExistence(statements[7], "row", "insert") {
		t.Error("a throw that uses the binding is not a plain guard")
	}
}

func TestSameDatabase(t *testing.T) {
	for _, test := range []struct {
		left, right string
		same        bool
	}{
		{"db", "db", true},
		{"db", "tx", false},
		{"this.db", "this.db", true},
		{"this.db", "this.tx", false},
		{"other.db", "other.db", false},
		{"db", "this.db", false},
	} {
		if got := sameDatabase(expressionOf(test.left), expressionOf(test.right)); got != test.same {
			t.Errorf("sameDatabase(%s, %s) = %v", test.left, test.right, got)
		}
	}
}

func TestPlainPredicate(t *testing.T) {
	for _, test := range []struct {
		source string
		plain  bool
	}{
		{"eq(users.id, id)", true},
		{"and(eq(users.id, id), eq(users.org, org))", true},
		{"eq(users.id, 1)", false},
		{"eq(users.id, getId())", true},
		{"eq(users.id, getId(other()[0]))", false},
		{"eq(users?.id, id)", false},
		{"eq(a.b.c, id)", false},
		{"db.eq(users.id, id)", false},
		{"eq?.(users.id, id)", false},
	} {
		if got := plainPredicate(expressionOf(test.source)); got != test.plain {
			t.Errorf("plainPredicate(%s) = %v", test.source, got)
		}
	}
}

func TestInsertedFields(t *testing.T) {
	key := drizzleWritePreflightFieldValues{"email": "email"}
	for _, test := range []struct {
		source string
		want   drizzleWritePreflightFieldValues
	}{
		{"{ email }", drizzleWritePreflightFieldValues{"email": "email"}},
		{"{ email: email, name: 'x', active: true, nothing: null, n: 1, other: value }", drizzleWritePreflightFieldValues{"email": "email"}},
		{"{ name: 'x', email }", drizzleWritePreflightFieldValues{"email": "email"}},
		{"{ email: 'x' }", nil},
		{"{ email, ...rest }", nil},
		{"{ email, email: other }", nil},
		{"{ email, name: compute() }", drizzleWritePreflightFieldValues{"email": "email"}},
		{"{ name: compute(), email }", nil},
		{"{ email, [dynamic]: 1 }", nil},
	} {
		got := insertedFields(expressionOf("("+test.source+")").Expression(), key)
		if len(got) != len(test.want) || (got == nil) != (test.want == nil) {
			t.Errorf("insertedFields(%s) = %v, want %v", test.source, got, test.want)
			continue
		}
		for name, value := range test.want {
			if got[name] != value {
				t.Errorf("insertedFields(%s)[%s] = %q, want %q", test.source, name, got[name], value)
			}
		}
	}
}

func TestSameFieldValues(t *testing.T) {
	left := drizzleWritePreflightFieldValues{"a": "x", "b": "y"}
	if !sameFieldValues(left, drizzleWritePreflightFieldValues{"b": "y", "a": "x"}) ||
		sameFieldValues(left, drizzleWritePreflightFieldValues{"a": "x"}) ||
		sameFieldValues(left, drizzleWritePreflightFieldValues{"a": "x", "b": "z"}) ||
		sameFieldValues(left, drizzleWritePreflightFieldValues{"a": "x", "c": "y"}) {
		t.Error("sameFieldValues compares names and values")
	}
}

func TestExitsEarly(t *testing.T) {
	for _, test := range []struct {
		statement string
		exits     bool
	}{
		{"{ log(); return 1; }", true},
		{"{ throw new Error(); }", true},
		{"{ return 1; log(); }", false},
		{"{}", false},
		{"return;", true},
		{"log();", false},
	} {
		statement := parseSource("function f() { if (a) " + test.statement + " }").Statements.Nodes[0].Body().Statements()[0].AsIfStatement().ThenStatement
		if got := exitsEarly(statement); got != test.exits {
			t.Errorf("exitsEarly(%s) = %v", test.statement, got)
		}
	}
}

func TestHasMutatingGetterAndPrototype(t *testing.T) {
	for _, test := range []struct {
		source   string
		mutating bool
		proto    bool
	}{
		{"{ limits: {} }", false, false},
		{"{ get limits() { return this.other; } }", true, false},
		{"{ get limits() { return 1; } }", false, false},
		{"{ ...{ get limits() { return 1; } } }", true, false},
		{"{ ...{ ...{ get a() { return 1; } } } }", true, false},
		{"{ ...other }", false, false},
		{"{ __proto__: base }", false, true},
		{"{ __proto__: null }", false, false},
		{"{ ['__proto__']: base }", false, false},
	} {
		object := expressionOf("(" + test.source + ")").Expression()
		if got := hasMutatingGetter(object); got != test.mutating {
			t.Errorf("hasMutatingGetter(%s) = %v", test.source, got)
		}
		if got := hasUnknownPrototype(object); got != test.proto {
			t.Errorf("hasUnknownPrototype(%s) = %v", test.source, got)
		}
	}
}

func TestUploadHelper(t *testing.T) {
	multer := uploadHelper("multer", true)
	if multer == nil || multer.index != 0 || multer.kind != uploadHelperMulter || multer.packages[0] != "multer" {
		t.Errorf("uploadHelper(multer) = %+v", multer)
	}
	if helper := uploadHelper("busboy", true); helper == nil || helper.kind != uploadHelperBusboy {
		t.Errorf("uploadHelper(busboy) = %+v", helper)
	}
	if helper := uploadHelper("express-fileupload", true); helper == nil || helper.kind != uploadHelperFileupload {
		t.Errorf("uploadHelper(express-fileupload) = %+v", helper)
	}
	for name, index := range map[string]int{"FileInterceptor": 1, "FilesInterceptor": 2, "FileFieldsInterceptor": 1, "AnyFilesInterceptor": 0} {
		if helper := uploadHelper(name, true); helper == nil || helper.index != index || helper.kind != uploadHelperNestPackage {
			t.Errorf("uploadHelper(%s) = %+v", name, helper)
		}
	}
	if uploadHelper("upload", true) != nil || uploadHelper("", false) != nil || uploadHelper("constructor", true) != nil {
		t.Error("uploadHelper must reject names that are not upload helpers")
	}
}

func TestIsJSONNumber(t *testing.T) {
	for raw, want := range map[string]bool{"5242880": true, "-1": true, "1.5e3": true, "null": false, "\"5\"": false, "true": false, "[1]": false, "": false} {
		if got := isJSONNumber(json.RawMessage(raw)); got != want {
			t.Errorf("isJSONNumber(%q) = %v", raw, got)
		}
	}
}

func TestFixAdviceAndKeyLabel(t *testing.T) {
	if got := keyLabel([]string{"email", "orgId"}); got != "`email` and `orgId`" {
		t.Errorf("keyLabel = %q", got)
	}
	key := keyLabel([]string{"email"})
	for library, prefix := range map[findCreateLibrary]string{
		libraryPrisma:    "Add a unique constraint on `email` and let the insert fail (catch Prisma P2002",
		libraryTypeorm:   "Add a unique constraint on `email` and let the insert fail (catch Prisma P2002",
		librarySequelize: "Add a unique constraint on `email` and let the insert fail (catch `UniqueConstraintError`)",
		libraryMongoose:  "Add a unique index on `email` and let the insert fail (catch duplicate key error 11000)",
		libraryMongodb:   "Add a unique index on `email` and let the insert fail (catch duplicate key error 11000)",
		libraryMikroOrm:  "Add a unique constraint on `email` and let the insert fail (catch `UniqueConstraintViolationException`)",
		libraryKnex:      "Add a unique constraint on `email` and use `.onConflict([...]).ignore()`",
		libraryObjection: "Add a unique constraint on `email` and use `.onConflict([...]).ignore()`",
		libraryKysely:    "Add a unique constraint on `email` and use `.onConflict((oc)",
	} {
		if got := fixAdvice(library, key); !strings.HasPrefix(got, prefix) || !strings.HasSuffix(got, ". ") {
			t.Errorf("fixAdvice(%s) = %q", library, got)
		}
	}
}
