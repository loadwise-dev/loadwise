package quality

import "testing"

func TestStreamBridgeCasts(test *testing.T) {
	const imports = "import { Readable as Reader } from 'node:stream';\nimport type { ReadableStream as Web } from 'node:stream/web';\n"
	const call = "Reader.fromWeb(Stream.toReadableStream(source) as unknown as Web<Uint8Array>)"
	for _, sample := range []struct{ name, source, want string }{
		{"web stream bridge", imports + call, streamBridgeReason},
		{"arbitrary input", imports + "Reader.fromWeb(value as unknown as Web<Uint8Array>)", ""},
		{"another target", imports + "Reader.fromWeb(Stream.toReadableStream(source) as unknown as Record<string, string>)", ""},
		{"another call", imports + "Reader.from(Stream.toReadableStream(source) as unknown as Web<Uint8Array>)", ""},
		{"local method", imports + "function read(Reader: Adapter) { return " + call + " }", ""},
		{"local type", imports + "function read() { type Web<T> = T[]; return " + call + " }", ""},
		{"second argument", imports + "Reader.fromWeb(stream, Stream.toReadableStream(source) as unknown as Web<Uint8Array>)", ""},
		{"other module", "import {Readable as Reader, ReadableStream as Web} from './reader';\n" + call, ""},
	} {
		got := onlyReason(test, sample.name, "src/upload.ts", sample.source, "double-type-assertion", nil)
		if got != sample.want {
			test.Errorf("%s: reason = %q, want %q", sample.name, got, sample.want)
		}
	}
}

func TestSocketFlagCasts(test *testing.T) {
	const imports = "import type { GetServerSidePropsContext as Context } from 'next';\n"
	const check = "(ctx.req.socket as unknown as { encrypted: boolean }).encrypted"
	const route = "async function page(ctx: Context) { return " + check + " ? 'secure' : 'plain' }"
	for _, sample := range []struct{ name, source, want string }{
		{"server context", imports + route, socketFlagReason},
		{"proxy fallback", imports + "function page(ctx: Context) { return forwarded || " + check + " ? 1 : 0 }", socketFlagReason},
		{"node request", "import type {IncomingMessage} from 'http'; function read(req: IncomingMessage) { if ((req.socket as unknown as { encrypted: boolean }).encrypted) return 1 }", socketFlagReason},
		{"custom context", "type Context = Request;\n" + route, ""},
		{"inner parameter", imports + "function page(ctx: Context) { return (ctx: Other) => " + check + " ? 1 : 0 }", ""},
		{"flag as string", imports + "function page(ctx: Context) { return (ctx.req.socket as unknown as { encrypted: string }).encrypted ? 1 : 0 }", ""},
		{"other property", imports + "function page(ctx: Context) { return (ctx.req.socket as unknown as { open: boolean }).open ? 1 : 0 }", ""},
		{"assignment", imports + "function page(ctx: Context) { " + check + " = true }", ""},
		{"not a boolean probe", imports + "function page(ctx: Context) { return " + check + " }", ""},
	} {
		got := onlyReason(test, sample.name, "src/route.ts", sample.source, "double-type-assertion", nil)
		if got != sample.want {
			test.Errorf("%s: reason = %q, want %q", sample.name, got, sample.want)
		}
	}
}
