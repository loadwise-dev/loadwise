package jsv

import "testing"

const findingJSON = `{"ruleId":"example","file":"src/client.ts","line":12,"fix":{"changes":[{"before":"first","after":"second"}]}}`

func FuzzParseRoundTrip(f *testing.F) {
	f.Add(findingJSON)
	f.Add(`{"b":1,"2":null,"a":"\u00e9","b":[false,-0,1e20]}`)
	f.Add(`{"unclosed":[`)
	f.Fuzz(func(t *testing.T, text string) {
		value, err := Parse(text)
		if err != nil {
			return
		}
		canonical := MustStringify(value, 0)
		again, err := Parse(canonical)
		if err != nil {
			t.Fatal(err)
		}
		if MustStringify(again, 0) != canonical {
			t.Fatal("canonical JSON changed after a second parse")
		}
	})
}

func BenchmarkParseFinding(b *testing.B) {
	b.ReportAllocs()
	b.SetBytes(int64(len(findingJSON)))
	for b.Loop() {
		if _, err := Parse(findingJSON); err != nil {
			b.Fatal(err)
		}
	}
}
