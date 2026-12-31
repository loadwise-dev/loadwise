package coreresource

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// programFS lets the runtime classification find the scan the file system belongs to.
type programFS struct {
	vfs.FS
	program *rule.Program
}

func (files *programFS) LoadwiseProgram() *rule.Program { return files.program }
func (files *programFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

func TestSocketParseCrash(t *testing.T) {
	const server = `import { WebSocketServer } from "ws"; const wss = new WebSocketServer({ port: 80 });
wss.on("connection", (socket) => { socket.on("message", `
	remote := func(listener string) string {
		return `import { randomUUID } from "node:crypto";
const URL_OF_LOGS = "wss://logs.example.com/build";
export function open() { const connection = { ws: new WebSocket(URL_OF_LOGS) };
connection.ws.addEventListener("message", ` + listener + `) }`
	}
	for _, test := range []struct {
		name, source string
		extra        string
		proven       bool
	}{
		{"server client", server + `(raw) => { JSON.parse(raw.toString()) }) })`, "", true},
		{"remote server", remote(`(event) => { JSON.parse(event.data) }`), "", true},
		{"ws client", `import WebSocket from "ws"; const socket = new WebSocket("wss://feed.example.com"); socket.onmessage = (event) => { JSON.parse(String(event.data)) }`, "", true},
		{"try", server + `(raw) => { try { JSON.parse(raw.toString()) } catch {} }) })`, "", false},
		{"helper", server + `(raw) => { const read = () => JSON.parse(raw.toString()); try { read() } catch {} }) })`, "", false},
		{"async", server + `async (raw) => { JSON.parse(raw.toString()) }) })`, "", false},
		{"other text", server + `(raw) => { JSON.parse(localStorage.getItem("x")!) }) })`, "", false},
		{"browser", `const socket = new WebSocket("wss://feed.example.com"); socket.onmessage = (event) => { JSON.parse(event.data) }; export {}`, "", false},
		{"local peer", `import WebSocket from "ws"; const socket = new WebSocket("ws://localhost:3000"); socket.on("message", (raw) => { JSON.parse(String(raw)) })`, "", false},
		{"unknown peer", `import WebSocket from "ws"; declare const url: string; const socket = new WebSocket(url); socket.on("message", (raw) => { JSON.parse(String(raw)) })`, "", false},
		{"socket.io", `import { Server } from "socket.io"; const io = new Server(); io.on("connection", (socket) => { socket.on("message", (data) => { JSON.parse(data) }) })`, "", false},
		{"kept alive", server + `(raw) => { JSON.parse(raw.toString()) }) })`, `process.on("uncaughtException", console.error)`, false},
	} {
		for _, proofOnly := range []bool{false, true} {
			project := testprogram.New(t, map[string]string{"server.ts": test.source, "main.ts": test.extra})
			file := project.File(t, "server.ts")
			project.Engine.FS = &programFS{project.FS, project.Engine}
			project.Engine.Scan.FS = project.Engine.FS
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
			context.Scan.ProofOnlyRules = map[string]bool{parseRule: proofOnly}
			proven := false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				proven = report.Details != nil && report.Details.String("confidenceReason") == evidence.SocketParseCrash &&
					report.ContextualReason == ""
			}
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					checkJsonParse(node, context)
				}
			}
			if proven != test.proven {
				t.Errorf("%s proofOnly=%t: proven=%t, want %t", test.name, proofOnly, proven, test.proven)
			}
		}
	}
}
