package contracts

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// Each input once ended the process or took quadratic time in a naive port; none may now.
func TestHostileContractsEndQuickly(t *testing.T) {
	const size = 3 << 20
	repeated := func(piece string) string { return strings.Repeat(piece, size/len(piece)) }
	// The largest text the TypeScript parser is given.
	source := func(piece string) string { return strings.Repeat(piece, (maxSourceBytes-len(piece))/len(piece)) }
	read := func(string, string, string) (moduleSource, bool) { return moduleSource{}, false }
	typescript := map[string]string{
		"brackets": source("["), "unary": source("!"), "negation": source("- "), "assignments": source("a="),
		"arrows": source("a=>"), "conditionals": source("a?b:"), "conditions": source("if(a)"),
		"types": "let x: " + source("A<"), "awaits": source("await "), "members": source("a."),
		"routers": "import { initTRPC } from '@trpc/server'; const t = initTRPC.create(); const a0 = t.router({ x: a1, y: a1 });" +
			strings.Join(doublingRouters(40), "") + "export const api = a0;",
	}
	for name, text := range typescript {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			_ = contractPanic(func() { compareTrpc(text, text, "api.ts", read, nil) })
			if elapsed := time.Since(start); elapsed > 30*time.Second {
				t.Errorf("took %s", elapsed)
			}
		})
	}
	others := map[string]func() error{
		"proto blocks": func() error { _, err := protobufRPCNames(repeated("message a {")); return err },
		"proto oneofs": func() error { _, err := protobufRPCNames("message a {" + repeated("oneof b {")); return err },
		"proto quotes": func() error { _, err := protobufRPCNames(repeated(`"\`)); return err },
		"proto comments": func() error {
			_, err := protobufRPCNames(repeated("/*a"))
			return err
		},
		"json":        func() error { _, err := parseDocument(repeated("[")); return err },
		"yaml":        func() error { _, err := parseYAML(repeated("[")); return err },
		"yaml dashes": func() error { _, err := parseYAML(repeated("- ") + "a\nb: 1"); return err },
	}
	for name, parse := range others {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			if parse() == nil {
				t.Error("accepted")
			}
			if elapsed := time.Since(start); elapsed > 30*time.Second {
				t.Errorf("took %s", elapsed)
			}
		})
	}
}

func doublingRouters(count int) []string {
	var declarations []string
	for index := 1; index < count; index++ {
		next := "a" + strconv.Itoa(index+1)
		declarations = append(declarations, "const a"+strconv.Itoa(index)+" = t.router({ x: "+next+", y: "+next+" });")
	}
	return append(declarations, "const a"+strconv.Itoa(count)+" = t.router({});")
}

func TestHostileGraphqlTokensEndQuickly(t *testing.T) {
	const size = 1 << 20
	for name, piece := range map[string]string{"blank lines": "\n", "unclosed strings": `"\`, "unclosed blocks": `\"""`} {
		t.Run(name, func(t *testing.T) {
			jsretest.FinishesSoon(t, func() { tokenize(strings.Repeat(piece, size/len(piece))) })
		})
	}
}
