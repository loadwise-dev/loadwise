package authcryptosecrets

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestAConnectionThatOnlyReadsTheCertificateIsContextual(t *testing.T) {
	const readAndClose = "{ rejectUnauthorized: false }, () => { use(socket.getPeerCertificate()); socket.destroy(); });"
	const connect = "const socket = tls.connect({ host, port: 443, rejectUnauthorized: false }"
	for _, test := range []struct {
		name, body string
		want       bool
	}{
		{"read in the callback", connect + `, () => { use(socket.getPeerCertificate(true)); socket.end(); });
			socket.on('error', () => { socket.destroy(); });`, true},
		{"read on an event", connect + `); socket.setTimeout(500);
			socket.once('secureConnect', () => use(socket.authorized, socket.getPeerX509Certificate()?.fingerprint256));`, true},
		{"named import", "import { connect } from 'tls'; const socket = connect(" + readAndClose, true},
		{"default import", "import nodeTls from 'tls'; const socket = nodeTls.connect(" + readAndClose, true},
		{"kept in a const", "import nodeTls from 'tls'; const connect = nodeTls.connect; const socket = connect(" + readAndClose, true},
		{"another library", "import { connect } from 'mqtt'; const socket = connect(" + readAndClose, false},
		{"listens for nothing", connect + "); socket.getPeerCertificate(); socket.on();", false},
		{"writes", connect + `, () => { use(socket.getPeerCertificate()); socket.write('secret'); });`, false},
		{"sends with end", connect + `, () => { use(socket.getPeerCertificate()); socket.end('secret'); });`, false},
		{"reads data", connect + `); socket.getPeerCertificate(); socket.on('data', use);`, false},
		{"passes the socket on", connect + `); socket.getPeerCertificate(); use(socket);`, false},
		{"never reads the certificate", connect + `); socket.on('error', use);`, false},
		{"shared options", `const options = { rejectUnauthorized: false };
			const socket = tls.connect(options); socket.getPeerCertificate();`, false},
	} {
		project := testprogram.New(t, map[string]string{
			"probe.ts": "import * as tls from 'node:tls';\ndeclare const host: string;\ndeclare function use(...values: unknown[]): void;\n" + test.body,
		})
		file := project.File(t, "probe.ts")
		property := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsPropertyAssignment(node) && node.Name().Text() == "rejectUnauthorized"
		})
		context := securityContextOf(rule.NewContext(project.Engine.Scan, project.Engine, file, "sec"))
		if got := isCertificateProbe(property, context); got != test.want {
			t.Errorf("%s: %v, want %v", test.name, got, test.want)
		}
	}
}
