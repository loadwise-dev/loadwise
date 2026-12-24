package coresuspicious

import "testing"

func TestModuleMarkerIsNotUnreachableCode(t *testing.T) {
	for source, want := range map[string]bool{
		"throw new Error('No default entry point.');\nexport {};":           false,
		"throw new Error('No default entry point.');\nstart();\nexport {};": true,
		"throw new Error('No default entry point.');\nexport { start };":    true,
	} {
		if got := unreachableCode(parseSource(source).AsNode()) != nil; got != want {
			t.Errorf("%q: reported %v, want %v", source, got, want)
		}
	}
}
