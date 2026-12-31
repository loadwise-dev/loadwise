package jskit

import "testing"

func TestLocaleCompareNumeric(t *testing.T) {
	cases := []struct {
		left, right string
		want        int
	}{
		{"0000_init.sql", "0001_add_client_id.sql", -1},
		{"0000_init.sql", "0002_amusing_puma.sql", -1},
		{"0001_add_client_id.sql", "0002_amusing_puma.sql", -1},
		{"0000_a", "0_a", 0},
		{"0_a", "0000_a", 0},
		{"00", "0", 0},
		{"01", "1", 0},
		{"01a", "1b", -1},
		{"1a", "01b", -1},
		{"V2__a", "V10__b", -1},
		{"V10__b", "V2__a", 1},
		{"0000_init.sql", "0000_init.sql", 0},
		// As Node orders them: case and accents only decide when all letters and numbers agree.
		{"V1__b", "v2__a", -1},
		{"A10", "a2", 1},
		{"é1", "e2", -1},
		{"B.", "b0", -1},
		{"-01", "-.", 1},
	}
	for _, tc := range cases {
		if got := LocaleCompareNumeric(tc.left, tc.right); got != tc.want {
			t.Errorf("LocaleCompareNumeric(%q, %q) = %d, want %d", tc.left, tc.right, got, tc.want)
		}
		if got := LocaleCompareNumeric(tc.right, tc.left); got != -tc.want {
			t.Errorf("LocaleCompareNumeric(%q, %q) = %d, want %d", tc.right, tc.left, got, -tc.want)
		}
	}
}
