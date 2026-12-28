package frontendfrontend2

import "testing"

func TestCleanupUnderAConditionThatCanChange(t *testing.T) {
	const release = ` id = setInterval(tick, 9); } return () => { if (`
	for name, test := range map[string]struct{ body, want string }{
		"property of a shared object": {`let id: any; if (other.playing) {` + release + `other.playing) clearInterval(id); };`, unproven},
		"call":                        {`let id: any; if (other()) {` + release + `other()) clearInterval(id); };`, unproven},
		"variable set again":          {`let id: any; let on = open; if (on) {` + release + `on) clearInterval(id); }; on = false;`, unproven},
		"member of a kept element":    {`let id: any; const video = other.video; if (!video.paused) {` + release + `!video.paused) clearInterval(id); };`, unproven},
		"parameter":                   {`let id: any; if (open) {` + release + `open) clearInterval(id); };`, noFinding},
		"member of the props":         {`let id: any; if (props.live) {` + release + `props.live) clearInterval(id); };`, noFinding},
		"constant":                    {`let id: any; const live = other.live; if (live && open) {` + release + `live && open) clearInterval(id); };`, noFinding},
	} {
		source := `import { useEffect } from "react"; declare const tick: () => void, other: any;
export function Clock({ open }: { open: boolean }, props: any) { useEffect(() => { ` + test.body + ` }, [open]); return null; }`
		if got := findingState(t, "Clock.tsx", source, "react-missing-cleanup"); got != test.want {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}
