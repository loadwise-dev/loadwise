package authcryptocomparison

import (
	"math"
	"slices"
	"testing"
)

func TestSplitKeepingColons(test *testing.T) {
	cases := map[string][]string{
		"":         {},
		"a":        {"a"},
		"a:b":      {"a", ":", "b"},
		":a:":      {":", "a", ":"},
		"::":       {":", ":"},
		"user:":    {"user", ":"},
		"x:realm:": {"x", ":", "realm", ":"},
	}
	for input, expected := range cases {
		if actual := splitKeepingColons(input); !slices.Equal(actual, expected) {
			test.Errorf("splitKeepingColons(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestToInt32(test *testing.T) {
	cases := map[float64]int32{
		0:             0,
		1:             1,
		-1:            -1,
		65536:         65536,
		2147483648:    -2147483648,
		4294967301:    5,
		-4294967295:   1,
		1.9:           1,
		-1.9:          -1,
		math.Inf(1):   0,
		math.NaN():    0,
		2147483647.5:  2147483647,
		-2147483649.2: 2147483647,
	}
	for input, expected := range cases {
		if math.IsNaN(input) {
			continue
		}
		if actual := toInt32(input); actual != expected {
			test.Errorf("toInt32(%v) = %d, want %d", input, actual, expected)
		}
	}
	if actual := toInt32(math.NaN()); actual != 0 {
		test.Errorf("toInt32(NaN) = %d, want 0", actual)
	}
}

func TestExponentiate(test *testing.T) {
	if actual := exponentiate(2, 16); actual != 65536 {
		test.Errorf("2 ** 16 = %v", actual)
	}
	if actual := exponentiate(1, math.Inf(1)); !math.IsNaN(actual) {
		test.Errorf("1 ** Infinity = %v, want NaN", actual)
	}
	if actual := exponentiate(-1, math.Inf(-1)); !math.IsNaN(actual) {
		test.Errorf("-1 ** -Infinity = %v, want NaN", actual)
	}
	if actual := exponentiate(2, math.NaN()); !math.IsNaN(actual) {
		test.Errorf("2 ** NaN = %v, want NaN", actual)
	}
}

func TestIsPasswordName(test *testing.T) {
	cases := map[string]bool{
		"":                   false,
		"password":           true,
		"userPassword":       true,
		"PASSWD_HASH":        true,
		"userPwd":            true,
		"pass":               true,
		"resetPasswordToken": false,
		"passwordField":      false,
		"passport":           false,
		"verificationCode":   false,
		"newPasswordEmail":   false,
	}
	for name, expected := range cases {
		if actual := isPasswordName(name); actual != expected {
			test.Errorf("isPasswordName(%q) = %v, want %v", name, actual, expected)
		}
	}
}

func TestWithoutWhitespace(test *testing.T) {
	if actual := withoutWhitespace("req .\n user\u00a0"); actual != "req.user" {
		test.Errorf("withoutWhitespace = %q", actual)
	}
}

func TestIsUpperCaseStart(test *testing.T) {
	cases := map[string]bool{"": false, "A": true, "Zebra": true, "a": false, "1": false, "\u00c9": false}
	for text, expected := range cases {
		if actual := isUpperCaseStart(text); actual != expected {
			test.Errorf("isUpperCaseStart(%q) = %v, want %v", text, actual, expected)
		}
	}
}

func TestSecretNamePattern(test *testing.T) {
	cases := map[string]bool{
		"signature":    true,
		"userPassword": true,
		"apiKey":       true,
		"csrf":         true,
		"tokenType":    false,
		"APITOKEN":     true,
		"secretary":    false,
	}
	for name, expected := range cases {
		if actual := secretName.Test(name); actual != expected {
			test.Errorf("secretName.Test(%q) = %v, want %v", name, actual, expected)
		}
	}
}
