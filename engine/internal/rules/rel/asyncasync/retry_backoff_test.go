package asyncasync

import "testing"

func TestIsRetryName(t *testing.T) {
	cases := map[string]bool{
		"maxRetries":    true,
		"ATTEMPTS_LEFT": true,
		"MAXRETRIES":    true,
		"retrycount":    true,
		"attempt1":      true,
		"entries":       false,
		"countries":     false,
		"registry":      false,
		"tries":         true,
		"queue":         false,
		"":              false,
	}
	for name, expected := range cases {
		if actual := isRetryName(name); actual != expected {
			t.Errorf("isRetryName(%q) = %v, want %v", name, actual, expected)
		}
	}
}

func TestDelayName(t *testing.T) {
	cases := map[string]bool{
		"sleep":      true,
		"Sleep":      true,
		"backoffFor": true,
		"waitFor":    true,
		"awaitIt":    false,
		"setTimeout": true,
		"pauseAll":   true,
		"fetch":      false,
	}
	for name, expected := range cases {
		if actual := delayName.Test(name); actual != expected {
			t.Errorf("delayName.Test(%q) = %v, want %v", name, actual, expected)
		}
	}
}

func TestQueryMethodsPattern(t *testing.T) {
	cases := map[string]bool{
		"findMany": true,
		"find":     true,
		"get":      true,
		"getById":  true,
		"getter":   false,
		"update":   true,
		"query":    true,
		"send":     false,
		"":         false,
	}
	for name, expected := range cases {
		if actual := queryMethods.Test(name); actual != expected {
			t.Errorf("queryMethods.Test(%q) = %v, want %v", name, actual, expected)
		}
	}
}
