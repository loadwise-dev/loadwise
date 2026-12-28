package system

import "testing"

// Only the five HTML spaces are trimmed from a script type, so another space keeps the script as code.
func TestCompactHTMLDataBlocksTrimsOnlyHTMLSpaces(t *testing.T) {
	cases := []struct{ name, input, want string }{
		{"every HTML space",
			"<script type=\"\t\n\f\r application/ld+json \r\f\n\t\">[1]</script>\n",
			"<script type=\"\t\n\f\r application/ld+json \r\f\n\t\"></script>\n"},
		{"a vertical tab", "<script type=\"application/json\v\">[1]</script>\n", ""},
	}
	for _, testCase := range cases {
		got := CompactHTMLDataBlocks([]byte(testCase.input), len(testCase.input), MaxComponentSourceBytes)
		if (got == nil) != (testCase.want == "") || string(got) != testCase.want {
			t.Errorf("%s: got %q, want %q", testCase.name, got, testCase.want)
		}
	}
}
