package sharedmisc

import (
	"slices"
	"strings"
	"testing"
)

func TestCallerInventoryPunctuationAndLookahead(t *testing.T) {
	longComment := "/*" + strings.Repeat("x", maxCallLookahead+1) + "*/"
	for _, sample := range []struct {
		text    string
		names   []string
		wrapped []string
	}{
		{"load!(one); load?.(two); (save!)(three);", []string{"load", "save"}, []string{"save"}},
		{"read(); read /* log() */ (item); read!(); save!(item); save /* trace() */ (item);", []string{"read", "log", "save", "trace"}, []string{"save"}},
		{"size / count; label!: string; name != value; size /* info */ (); label!();", []string{"size", "label"}, []string{"size", "label"}},
		{"(save)(one); (save)(two); emit(); emit!(three); (save)?.(four);", []string{"save", "emit"}, []string{"save"}},
		{"(emit)\u2003?.\r\n(input); read!<T>(); emit(); (emit)(item);", []string{"emit", "read"}, []string{"read"}},
		{"(load /*note*/)(input); load /*trace*/ (item); load?.(); load!();", []string{"load"}, nil},
		{"read(); (close)", []string{"read"}, nil},
		{"read(); close?.", []string{"read"}, nil},
		{"list /* café inner() */ /* β */\u2028?.(key);", []string{"list", "inner"}, []string{"list"}},
		{"read /**/\u00a0<T>(); load /* unterminated (", []string{"read", "unterminated"}, []string{"read"}},
		{"read /*/ ();", nil, nil},
		{"read /*" + strings.Repeat("x", maxCallLookahead-4) + "*/; other()", []string{"read", "other"}, []string{"read"}},
		{"read /*" + strings.Repeat("x", maxCallLookahead-3) + "*/ ();", []string{"read"}, []string{"read"}},
		{"load " + longComment + ";", nil, nil},
		{"load " + longComment + " ();", []string{"load"}, []string{"load"}},
		{"load " + longComment + " <Result>(); load?.();", []string{"load"}, nil},
		{"x! == y; x !== y; a / b; a?.b();", []string{"b"}, nil},
		{"$run2\u00a0?.\u2028<T>(); _read\uFEFF(); 02$_();", []string{"$run2", "_read", "$_"}, nil},
		{"open // keep\u2028(); close // keep\u2029();", []string{"open", "keep", "close"}, []string{"open", "close"}},
	} {
		inventory := CallerNames("caller.ts", sample.text)
		if got := inventory.Values(); !slices.Equal(got, sample.names) {
			t.Errorf("index for %q = %q, want %q", sample.text, got, sample.names)
		}
		for _, name := range sample.names {
			if got := inventory.WrappedOnly(name); got != slices.Contains(sample.wrapped, name) {
				t.Errorf("wrapped candidate %q in %q = %v", name, sample.text, got)
			}
		}
	}
}
