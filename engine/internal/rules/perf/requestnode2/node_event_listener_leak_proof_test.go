package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestListenerConfirmsOnlyUnreleasedEffects(t *testing.T) {
	const source = `
	import {useEffect, useRef} from 'react';
	declare const bus: any, other: any;
	export function Proven({api, onSelect, open}) {
		useEffect(() => { bus.on("a", onSelect); }, [onSelect]);
		useEffect(() => { const resize = () => {}; window.addEventListener("b", resize); }, [open]);
		useEffect(() => {
			api.on("c", onSelect);
			api.on("d", onSelect);
			return () => { api?.off("d", onSelect); };
		}, [api, onSelect]);
		useEffect(() => {
			window.addEventListener("e", onSelect);
			return () => { document.removeEventListener("e", onSelect); };
		}, []);
		useEffect(() => {
			window.addEventListener("f", (event) => event);
			return () => window.removeEventListener("f", (event) => event);
		}, []);
	}
	export function Unproven({api, onSelect, open, socket}) {
		const node = useRef(null);
		const registered = useRef(false);
		useEffect(() => { window.addEventListener("g", onSelect); }, [open]);
		useEffect(() => { bus.on("h", onSelect); }, []);
		useEffect(() => { socket.on("i", () => {}); }, [socket]);
		useEffect(() => { node.current.addEventListener("j", () => {}); }, [open]);
		useEffect(() => { const emitter = create(); emitter.on("k", () => {}); }, [open]);
		useEffect(() => { if (registered.current) return; registered.current = true; bus.on("l", () => {}); }, [open]);
		useEffect(() => { api.on("m", onSelect); return other.subscribe(); }, [open]);
		useEffect(() => { api.on("n", onSelect); return () => api.destroy(); }, [open]);
		register(() => { bus.on("o", () => {}); }, [open]);
		useEffect(() => { bus.off("p"); bus.on("p", onSelect); }, [open]);
		useEffect(() => { bus.removeAllListeners(); bus.on("q", () => {}); }, [open]);
		useEffect(() => { bus.removeAllListeners("r"); bus.on("r", () => {}); }, [open]);
	}
	`
	project := testprogram.New(t, map[string]string{"listener.tsx": source})
	file := project.File(t, "listener.tsx")
	for _, onlyProof := range []bool{false, true} {
		scan := project.Engine.Scan
		scan.ProofOnlyRules = map[string]bool{"node-event-listener-leak": onlyProof}
		context := rule.NewContext(scan, project.Engine, file, "perf")
		var confirmed []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.UnreleasedListener {
				confirmed = append(confirmed, tsx.Arguments(report.Node)[0].Text())
			}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				checkNodeEventListenerLeak(node, context)
			}
		})
		if want := []string{"a", "b", "c", "e", "f"}; !slices.Equal(confirmed, want) {
			t.Errorf("onlyProof=%v confirmed = %v, want %v", onlyProof, confirmed, want)
		}
	}
}
