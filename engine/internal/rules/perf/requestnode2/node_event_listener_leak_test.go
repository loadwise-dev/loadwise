package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func listenerExpression(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/listener.ts", Path: "/listener.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0].Expression()
}

func TestListenerLifetimes(t *testing.T) {
	const source = `
	import type { FastifyInstance } from "fastify";
	declare const fastify: FastifyInstance;
	declare const handle: () => void;
	const event = "data";
	useEffect(() => {
		channel.on(event, handle);
		channel.on("ready", handle);
		return () => {
			const event = "ready";
			channel.off(event, handle);
		};
	});
	useEffect(() => {
		toggle.on();
		bus.on("change", handle);
		return () => {
			const handle = () => {};
			bus.off("change", handle);
		};
	});
	onMounted(() => {
		cell?.on(handle);
		events.ready.on(handle);
		pending.on(handle);
	});
	onBeforeUnmount(() => {
		cell?.off(handle);
		events.ready.off(handle);
		pending.off(other);
	});
	function ignored() {
		onUnmounted(() => pending.off(handle));
	}
	useEffect(() => {
		const first = app.addListener("open", handle);
		const second = enabled ? app.addListener("change", handle) : null;
		const last = app.addListener("close", handle);
		let replaced = app.addListener("replaced", handle);
		replaced = replacement;
		return () => {
			void first.then(subscription => subscription.remove());
			void second?.then(subscription => subscription.remove());
			void last.then(subscription => unrelated.remove());
			void replaced.then(subscription => subscription.remove());
		};
	});
	fastify.withTypeProvider().get("/", async (request, reply) => {
		request.raw.on("close", handle);
		reply.raw.on("finish", handle);
		shared.raw.on("close", handle);
	});
	fastify.get("/events", async (request, reply) => {
		bus.on("data", handle);
		unrelated.off("data", handle);
		other.on("finish", handle);
		other.off("finish", handle);
	});
	`
	checkListenerReports(t, source, []string{
		"channel.on(event, handle)", `bus.on("change", handle)`, "pending.on(handle)", `app.addListener("close", handle)`,
		`app.addListener("replaced", handle)`, `shared.raw.on("close", handle)`, `bus.on("data", handle)`,
	})
}

func checkListenerReports(t *testing.T, source string, want []string) {
	t.Helper()
	project := testprogram.New(t, map[string]string{"events.ts": source})
	main := project.File(t, "events.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		finding := listenerText(report.Node)
		if report.ContextualReason != "" {
			finding += " (contextual)"
		}
		reports = append(reports, finding)
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			checkNodeEventListenerLeak(node, context)
		}
	})
	if !slices.Equal(reports, want) {
		t.Errorf("listener reports = %q, want %q", reports, want)
	}
}

func TestListenerMotionEffectDisposer(t *testing.T) {
	const source = `
	import { useEffect } from "react";
	import { useSpring as spring, useMotionValue } from "motion/react";
	import { useSpring } from "./local";
	function View(value: number, listener: () => void) {
		const x = spring(value);
		const y = useMotionValue(value);
		const local = useSpring(value);
		useEffect(() => {
			if (!value) return;
			return x.on("change", listener);
		}, [value]);
		useEffect(() => y.on("change", listener), [value]);
		useEffect(() => { x.on("lost", listener); }, [value]);
		useEffect(() => local.on("change", listener), [value]);
		useEffect(async () => x.on("async", listener), [value]);
	}
	`
	checkListenerReports(t, source, []string{
		`x.on("lost", listener)`, `local.on("change", listener)`, `x.on("async", listener)`,
	})
}

func TestListenerVueRefRemainsContextual(t *testing.T) {
	const source = `
	import { onMounted, onUnmounted, ref } from "vue";
	const tabs = ref(), other = ref();
	function update() {}
	function redraw() {}
	onMounted(() => {
		const element = tabs.value;
		if (!element) return;
		element.addEventListener("scroll", update);
		element.addEventListener("scroll", redraw);
		element.addEventListener("click", update);
		element.addEventListener("change", update);
		element.addEventListener("blur", update, {capture: true});
	});
	onUnmounted(() => {
		tabs.value?.removeEventListener("scroll", update);
		other.value?.removeEventListener("click", update);
		tabs.value?.removeEventListener("change", update, true);
		tabs.value?.removeEventListener("blur", update, true);
	});
	`
	checkListenerReports(t, source, []string{
		`element.addEventListener("scroll", update) (contextual)`,
		`element.addEventListener("scroll", redraw)`,
		`element.addEventListener("click", update)`,
		`element.addEventListener("change", update)`,
		`element.addEventListener("blur", update, {capture: true}) (contextual)`,
	})
}

func TestListenerRequestReceiverOwnership(t *testing.T) {
	const source = `
	import http from "node:http";
	import fs, { createReadStream as openFile } from "node:fs";
	import * as files from "fs";
	import other from "custom-fs";
	import { reply } from "./shared";
	const stream = getSharedBus();
	const socket = getSocket();
	http.createServer((req, res) => {
		req.on("close", finish);
		res.on("finish", finish);
		stream.on("error", handle);
		socket.on("message", handle);
		reply.on("data", handle);
		fs.createReadStream(path).on("error", handle).pipe(res);
		openFile(path).on("error", handle).pipe(res);
		files.createReadStream(path).addListener("error", handle).pipe(res);
		other.createReadStream(path).on("error", handle).pipe(res);
		fs.createReadStream(path).on("error", handle).pipe(sharedSink);
		fs.createReadStream(path).on("data", processChunk);
		fs.createReadStream(path, { autoClose: false }).on("error", handle).pipe(res);
		save(fs.createReadStream(path).on("error", handle).pipe(res));
		{
			const fs = mock;
			fs.createReadStream(path).on("error", warn).pipe(res);
		}
	});
	`
	checkListenerReports(t, source, []string{
		`stream.on("error", handle)`,
		`socket.on("message", handle)`,
		`reply.on("data", handle)`,
		`other.createReadStream(path).on("error", handle)`,
		`fs.createReadStream(path).on("error", handle)`,
		`fs.createReadStream(path).on("data", processChunk)`,
		`fs.createReadStream(path, { autoClose: false }).on("error", handle)`,
		`fs.createReadStream(path).on("error", handle)`,
		`fs.createReadStream(path).on("error", warn)`,
	})
}

func TestListenerEffectiveReleaseOptions(t *testing.T) {
	const source = `
	useEffect(() => {
		const selfRemoving = { once: true };
		target.addEventListener("a", update, { signal: undefined });
		target.addEventListener("b", update, { once: true, ...{ once: false } });
		target.addEventListener("c", update, { signal, ["signal"]: null });
		target.addEventListener("d", update, selfRemoving);
		target.addEventListener("e", update, { ...{ once: true } });
		target.addEventListener("f", update, { ["signal"]: controller.signal });
		target.addEventListener("g", update, { ...{ passive: true } });
	});
	`
	checkListenerReports(t, source, []string{
		`target.addEventListener("a", update, { signal: undefined })`,
		`target.addEventListener("b", update, { once: true, ...{ once: false } })`,
		`target.addEventListener("c", update, { signal, ["signal"]: null })`,
		`target.addEventListener("g", update, { ...{ passive: true } })`,
	})
}

func TestListenerCaptureOptions(t *testing.T) {
	const source = `
	useEffect(() => {
		const options = { capture: true };
		target.addEventListener("scroll", update, options);
		target.addEventListener("click", update, { passive: true });
		target.addEventListener("blur", update, true);
		target.addEventListener("open", update);
		return () => {
			target.removeEventListener("scroll", update, true);
			target.removeEventListener("click", update, false);
			target.removeEventListener("blur", update);
			target.removeEventListener("open", update, { capture: true });
		};
	});
	`
	checkListenerReports(t, source, []string{
		`target.addEventListener("blur", update, true)`,
		`target.addEventListener("open", update)`,
	})
}

func TestListenerClassEmitterParameters(t *testing.T) {
	const source = `
	import { EventEmitter } from "node:events";
	class Reader {
		handlers = new Map<string, () => void>();
		handlerFor(field: string) { return this.handlers.get(field)!; }
		read() {}
		static read() {}
		init(events: EventEmitter, fields: string[]) {
			fields.forEach(field => {
				events.on(field, this.read);
				events.on("edited." + field, this.handlerFor(field));
				events.on("bound", this.read.bind(this));
				events.on("changed", this.read);
				events.on("position", this.read);
				events.on("static", this.read);
				events.on("default", this.read);
			});
		}
		reset(events: EventEmitter, fields: string[]) {
			fields.forEach(field => {
				events.removeListener(field, this.read);
				events.removeListener("edited." + field, this.handlerFor(field));
				events.removeListener("bound", this.read.bind(this));
				events.removeListener("changed", this.handlerFor(field));
			});
		}
		stop(other: EventEmitter, events: EventEmitter) {
			events.off("position", this.read);
		}
		static resetStatic(events: EventEmitter) {
			events.off("static", this.read);
		}
		stopDefault(events: EventEmitter = new EventEmitter()) {
			events.off("default", this.read);
		}
	}
	`
	checkListenerReports(t, source, []string{
		`events.on("bound", this.read.bind(this))`,
		`events.on("changed", this.read)`,
		`events.on("position", this.read)`,
		`events.on("static", this.read)`,
		`events.on("default", this.read)`,
	})
}

func TestRemoveAllListenersRespectsEmitterIdentity(t *testing.T) {
	const source = `
	declare class Bus {
		on(event: string, handle: () => void): void;
		removeAllListeners(event?: string): void;
	}
	const events = new Bus();
	const unrelated = new Bus();
	const alias = events;
	events.on("ready", () => {});
	unrelated.removeAllListeners();
	alias.removeAllListeners("ready");
	alias.removeAllListeners("other");
	{
		const events = new Bus();
		events.removeAllListeners("ready");
	}
	`
	project := testprogram.New(t, map[string]string{"events.ts": source})
	var calls []*ast.Node
	tsx.ForEachDescendant(project.File(t, "events.ts").AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	registration := calls[0]
	for index, removed := range []bool{false, true, false, false} {
		cleanup := calls[index+1]
		if removesAllListeners(cleanup, registration, project.Checker) != removed {
			t.Errorf("unexpected cleanup match for %s", listenerText(cleanup))
		}
	}
}

func TestListenerCleanupTarget(t *testing.T) {
	for _, test := range []struct {
		registration, cleanup string
		matches               bool
	}{
		{`bus.on("d\u0061ta", handle)`, "bus.off('data', (handle))", true},
		{"bus.on('🔥', handle)", "bus.removeListener(`🔥`, handle)", true},
		{"bus.on(kind.name, handle)", "bus.off((kind.name), handle)", true},
		{"bus.on('data', handle)", "bus.off('DATA', handle)", false},
		{"bus.on('data', handle)", "bus.off('data', other)", false},
		{"bus.on('data', fn.bind(this))", "bus.off('data', fn.bind(this))", false},
		{"bus.on('data', () => {})", "bus.off('data', () => {})", false},
		{"bus.on(handle)", "bus.off(handle)", true},
		{"bus.on(handle)", "bus.off(other)", false},
		{"bus.on(handle)", "other.off(handle)", false},
		{"bus.on(handle)", "bus.removeListener(handle)", false},
		{"bus.on('data', handle)", "bus.off(handle)", false},
		{"bus.on(obj.fn.bind(obj))", "bus.off(obj.fn.bind(obj))", false},
	} {
		got := matchesCleanupTarget(listenerExpression(test.cleanup), listenerExpression(test.registration), nil, nil)
		if got != test.matches {
			t.Errorf("%s then %s: got %v", test.registration, test.cleanup, got)
		}
	}
}

func TestListenerIteration(t *testing.T) {
	for _, test := range []struct {
		source  string
		bounded bool
	}{
		{"xs.map((item, index) => item)", true},
		{"xs.map((item, index, list) => item)", false},
		{"xs.reduce((sum, item, index) => sum)", true},
		{"xs.reduce((sum, item, index, list) => sum)", false},
		{"xs.forEach((...items) => {})", false},
		{"xs.map(function(item) {})", false},
	} {
		if got := readsListByIteration(listenerExpression(test.source)); got != test.bounded {
			t.Errorf("%s: got %v", test.source, got)
		}
	}
}

func TestResolveConstAliasLimit(t *testing.T) {
	const path = "/repo/a.ts"
	const source = `
        const first = "ready";
        const second = first;
        const third = (second as string);
        const fourth = third;
        let mutable = first;
        check(third, fourth, mutable);
    `
	fileSystem := vfstest.FromMap(map[string]string{path: source}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	statements := program.GetSourceFile(path).Statements.Nodes
	arguments := statements[len(statements)-1].Expression().Arguments()
	for index, expected := range []string{"ready", "first", "mutable"} {
		if got := ResolveConstAlias(arguments[index], typeChecker).Text(); got != expected {
			t.Errorf("alias %s resolved to %q, want %q", arguments[index].Text(), got, expected)
		}
	}
}
