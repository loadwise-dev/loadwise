package frontendfrontend2

import "testing"

func TestPerElementPositionAndMeasure(t *testing.T) {
	for body, want := range map[string]string{
		`card.style.bottom = offset + "px"; offset += card.offsetHeight + 8;`:            confirmed,
		`card.style.left = offset + "px"; offset += card.offsetWidth;`:                   confirmed,
		`card.style.left = offset + "px"; offset += card.offsetWidth; break;`:            unproven,
		`card.style.left = offset + "px"; offset += card.offsetWidth; return;`:           unproven,
		`card.style.left = await nextPosition(); offset += card.offsetWidth;`:            unproven,
		`card.style.left = offset + "px"; offset += card.offsetWidth + await nextGap();`: unproven,
		`card.style.color = tone; offset += card.offsetHeight;`:                          unproven,
		`probe.style.width = offset + "px"; offset += probe.offsetWidth;`:                unproven,
		`card.style.top = offset + "px"; offset += probe.offsetHeight;`:                  unproven,
		`offset += card.offsetHeight; card.style.top = offset + "px";`:                   unproven,
		`card.style.top = offset + "px"; if (ready) offset += card.offsetHeight;`:        unproven,
	} {
		source := `declare function nextPosition(): Promise<string>;
		declare function nextGap(): Promise<number>;
		export async function stack(cards: HTMLElement[], probe: HTMLElement, tone: string, ready: boolean) {
			let offset = 0;
			for (const card of cards) { ` + body + ` }
		}`
		if got := findingState(t, "Stack.ts", source, "dom-layout-thrashing"); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}

func TestLayoutLoopRequiresMultipleElements(t *testing.T) {
	for input, want := range map[string]string{
		"cards.slice(0, 1)": unproven,
		"cards.slice(0, 2)": confirmed,
		"single":            unproven,
	} {
		source := `export function stack(cards: HTMLElement[]) {
			const single = cards.slice(0, 1);
			let offset = 0;
			for (const card of ` + input + `) {
				card.style.left = offset + "px";
				offset += card.offsetWidth;
			}
		}`
		if got := findingState(t, "Stack.ts", source, "dom-layout-thrashing"); got != want {
			t.Errorf("%s: got %q, want %q", input, got, want)
		}
	}
}

func TestListenerRequiresRepeatedExecution(t *testing.T) {
	for _, sample := range []struct {
		handler, options, want string
	}{
		{"function", "{ once: false }", confirmed},
		{"function", "{ once: true }", noFinding},
		{"function", "{ once: singleUse }", noFinding},
		{"function", "{ once }", noFinding},
		{"function", "{ once: disabled }", confirmed},
		{"function", "single", noFinding},
		{"function", "{ ...single, once: false }", confirmed},
		{"function*", "{ once: false }", noFinding},
	} {
		source := `export function attach(table: HTMLTableElement) {
			const single = { once: true };
			const singleUse = true, once = true, disabled = false;
			document.addEventListener("mousemove", ` + sample.handler + ` () {
				document.body.classList.add("moving");
				const rows = table.querySelectorAll("tr");
				rows.forEach(row => { const box = row.getBoundingClientRect(); });
			}, ` + sample.options + `);
		}`
		if got := findingState(t, "Drag.ts", source, "dom-unthrottled-scroll-resize"); got != sample.want {
			t.Errorf("%s %s: got %q, want %q", sample.handler, sample.options, got, sample.want)
		}
	}
}

func TestListenerMeasuresFreshSelection(t *testing.T) {
	const sweep = `rows.forEach(row => { const box = row.getBoundingClientRect(); inspect(box); });`
	for body, want := range map[string]string{
		sweep: confirmed,
		`requestAnimationFrame(() => { ` + sweep + ` });`: noFinding,
		`if (pending) { ` + sweep + ` }`:                  unproven,
		`rows.forEach(row => { if (pending) return; const box = row.getBoundingClientRect(); inspect(box); });`: unproven,
		`rows.forEach(row => { const box = table.getBoundingClientRect(); inspect(box); });`:                    unproven,
		`const box = table.getBoundingClientRect(); inspect(box);`:                                              unproven,
	} {
		source := `declare function inspect(rect: DOMRect): void;
		export function attach(table: HTMLTableElement, pending: boolean) {
			const move = () => {
				if (!pending) document.body.classList.add("moving");
				const rows = table.querySelectorAll("tr");
				` + body + `
			};
			document.addEventListener("mousemove", move);
		}`
		if got := findingState(t, "Drag.ts", source, "dom-unthrottled-scroll-resize"); got != want {
			t.Errorf("%s: got %q, want %q", body, got, want)
		}
	}
}
