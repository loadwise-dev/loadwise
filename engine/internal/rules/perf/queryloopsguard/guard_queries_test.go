package queryloopsguard

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func guardSource(text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/guard.ts", Path: "/guard.ts"}, text, core.ScriptKindTS)
}

func TestGuardRegistrationOrder(t *testing.T) {
	text := `// app.useGlobalGuards(NotCalled)
    const providers = [
        {useExisting: Early, provide: APP_INTERCEPTOR},
        {provide: APP_GUARD, useClass: Later},
    ];
    app.useGlobalGuards(new Nested(First), $Other);
    app.useGlobalInterceptors(First);
    consumer.apply(Middleware, $Other).exclude('a').forRoutes('/*path');
    consumer.apply(Partial).forRoutes('/api');
    consumer.apply(ObjectStyle).forRoutes({path: "(.*)"});
    @UseGuards(First, Second)
    @Controller("x")
    export default abstract class Routes {
        @UseGuards(HandlerOnly) run() {}
    }`
	for _, source := range []*ast.SourceFile{nil, guardSource(text)} {
		observed := scanText(text, source)
		want := []string{"Later", "Early", "new", "Nested", "First", "$Other", "Middleware", "ObjectStyle"}
		if got := observed[globalScope].Values(); !slices.Equal(got, want) {
			t.Errorf("global registrations = %q, want %q", got, want)
		}
		if got := observed[controllerScope].Values(); !slices.Equal(got, []string{"First", "Second"}) {
			t.Errorf("controller registrations = %q", got)
		}
	}
}

func TestGuardMergeRegistrations(t *testing.T) {
	registrations := scanText("app.useGlobalGuards(A, B);", nil)
	mergeRegistrations(registrations, scanText("app.useGlobalGuards(B, C); @UseInterceptors(A) class C {}", nil))
	if !slices.Equal(registrations[globalScope].Values(), []string{"A", "B", "C"}) || !registrations[controllerScope].Has("A") {
		t.Fatal("expected ordered union with independent scope membership")
	}
}

func TestGuardUncachedEntry(t *testing.T) {
	for _, test := range []struct {
		declaration string
		want        string
	}{
		{"class G implements nest.CanActivate<Request> {canActivate(){db.find()}}", "canActivate"},
		{"class G extends Base {canActivate(){db.find()}}", "canActivate"},
		{"class G extends Base {intercept(){db.find()}}", ""},
		{"class G implements NestMiddleware {use(){const hit=redis.getItem(key); if(hit) return hit; db.find()}}", ""},
		{"class G implements NestMiddleware {use(){const hit=redis.get(key); if(response.hit) return response; db.find()}}", "use"},
		{"class G implements NestMiddleware {use(){const hit=redis.get(key); if(hit.value) return hit; db.find()}}", ""},
		{"class G implements NestMiddleware {use(){const hit=()=>redis.get(key); if(hit) return; db.find()}}", "use"},
		{"class G implements NestMiddleware {use(){function other(){const hit=redis.get(key)} if(hit) return; db.find()}}", "use"},
		{"class G implements NestMiddleware {use(){if(ready(()=>redis.get(key))) return; db.find()}}", "use"},
		{"class G implements NestMiddleware {use(){const hit=redis.get(key); db.find(); if(hit) return hit}}", "use"},
		{"class G implements NestInterceptor {intercept(){return cache.get(key) ?? db.find()}}", ""},
		{"class G implements NestInterceptor {intercept(){return cache['get'](key) ?? db.find()}}", ""},
		{"class G implements NestInterceptor {intercept(){return cache[method](key) ?? db.find()}}", "intercept"},
		{"class G implements NestInterceptor {intercept(){if(memo.peek(key)){()=>{return 1}} db.find()}}", "intercept"},
		{"class G implements CanActivate {canActivate(){return cache.getOrLoad(key,()=>this.fetch())} fetch(){db.find()}}", ""},
		{"class G implements CanActivate {canActivate(){return cache['getOrLoad'](key,()=>this.fetch())} fetch(){db.find()}}", ""},
		{"class G implements CanActivate, NestInterceptor {canActivate(){if(!cache.get(key))this.fetch()} intercept(){this.fetch()} fetch(){db.find()}}", "intercept"},
	} {
		source := guardSource(test.declaration)
		classNode := source.Statements.Nodes[0]
		method := classNode.Members()[len(classNode.Members())-1]
		var query *ast.Node
		for _, call := range collectDirectCalls(method.Body()) {
			if tsx.Text(source, call) == "db.find()" {
				query = call
			}
		}
		if query == nil {
			t.Fatal("test query missing in ", test.declaration)
		}
		got := ""
		if entry := uncachedEntry(query, method, classNode); entry != nil {
			got = entry.Name().Text()
		}
		if got != test.want {
			t.Errorf("uncachedEntry(%q) = %q, want %q", test.declaration, got, test.want)
		}
	}
}

func TestGuardLocalContainerCallbacks(t *testing.T) {
	for _, test := range []struct {
		expression string
		reached    []bool
	}{
		{"[0,()=>db.find()][1]()", []bool{true}},
		{"[0,()=>db.find()][0]()", []bool{false}},
		{"[...other,()=>db.find()][1]()", []bool{false}},
		{"({run:()=>first(),run:()=>second()}).run()", []bool{false, true}},
	} {
		source := guardSource(test.expression)
		body := source.Statements.Nodes[0]
		entries := collectLocalCallbacks(body, nil)
		reached := make(map[*ast.Node]bool)
		var next []*ast.Node
		markReachedCallbacks(body, entries, reached, &next, nil)
		got := make([]bool, len(entries))
		for index, entry := range entries {
			got[index] = reached[entry.node]
		}
		if !slices.Equal(got, test.reached) {
			t.Errorf("reached callbacks for %q = %v, want %v", test.expression, got, test.reached)
		}
	}
}
