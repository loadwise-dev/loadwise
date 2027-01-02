package source

import "testing"

func TestReturnAwaitKeepsReturnTokenSeparate(t *testing.T) {
	const prefix = "async function read(response: Response) { try { "
	const suffix = "; } catch { return null; } }"
	for _, test := range []struct {
		name, before, after string
	}{
		{"adjacent receiver", "return(response).json()", "return await (response).json()"},
		{"adjacent callee", "return(response.json)()", "return await (response.json)()"},
		{"non-ASCII prefix", "/* réponse 📦 */ return(response).json()", "/* réponse 📦 */ return await (response).json()"},
		{"comment boundary", "return/* parse */response.json()", "return/* parse */await response.json()"},
		{"optional receiver", "return response?.json()", "return await response?.json()"},
		{"automatic semicolon", "return\n(response).json()", ""},
		{"multiline comment", "return/*\n*/response.json()", ""},
		{"conditional", "return response.ok ? response.json() : response.text()", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := inputAt(t, "/app/read.ts", prefix+test.before+suffix, "return")
			result := returnAwaitFix(input)
			if test.after == "" {
				if result != nil {
					t.Fatalf("unexpected edit for %q", test.before)
				}
				return
			}
			if result == nil || !result.RequiresReview {
				t.Fatal("expected a review-required await edit")
			}
			if got, want := applied(input, result), prefix+test.after+suffix; got != want {
				t.Fatalf("got %q, want %q", got, want)
			}
		})
	}
}
