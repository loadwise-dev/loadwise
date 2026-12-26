package exposureprototype

import "testing"

func TestSemverGte(test *testing.T) {
	for _, example := range []struct {
		version string
		other   string
		valid   bool
		gte     bool
	}{
		{"4.17.21", "4.17.21", true, true},
		{"4.17.20", "4.17.21", true, false},
		{"v5.0.0", "4.17.21", true, true},
		{"4.17.21-beta.1", "4.17.21", true, false},
		{"4.17.22-beta.1", "4.17.21", true, true},
		{"0.11.8+build.5", "0.11.8", true, true},
		{"4.17", "4.17.21", false, false},
		{"latest", "4.17.21", false, false},
	} {
		parsed, valid := parseSemver(example.version)
		if valid != example.valid {
			test.Errorf("parseSemver(%q) valid = %v", example.version, valid)
			continue
		}
		if !valid {
			continue
		}
		other, _ := parseSemver(example.other)
		if got := parsed.gte(other); got != example.gte {
			test.Errorf("gte(%q, %q) = %v, want %v", example.version, example.other, got, example.gte)
		}
	}
}

func TestPrereleaseOrder(test *testing.T) {
	alpha, _ := parseSemver("1.0.0-alpha")
	alphaOne, _ := parseSemver("1.0.0-alpha.1")
	beta, _ := parseSemver("1.0.0-beta")
	numeric, _ := parseSemver("1.0.0-1")
	if !alphaOne.gte(alpha) || alpha.gte(alphaOne) {
		test.Error("alpha.1 must sort after alpha")
	}
	if !beta.gte(alphaOne) || alphaOne.gte(beta) {
		test.Error("beta must sort after alpha.1")
	}
	if !alpha.gte(numeric) || numeric.gte(alpha) {
		test.Error("a numeric identifier sorts before a word")
	}
}

func TestPublicPolicyAccess(test *testing.T) {
	for _, example := range []struct {
		policy string
		want   string
	}{
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject"}]}`, accessRead},
		{`{"Statement":{"Effect":"Allow","Principal":{"AWS":"*"},"Action":["s3:GetObject","s3:PutObject"]}}`, accessWrite},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:Get*"}]}`, accessRead},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:Get*"},{"Effect":"Deny","Principal":"*","Action":"s3:*"}]}`, ""},
		{`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Condition":{}}]}`, ""},
		{`{"Statement":[{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::1:root"},"Action":"s3:GetObject"}]}`, ""},
		{`{"Statement":[{"Effect":"Allow"}]}`, ""},
		{`not json`, ""},
	} {
		if got := publicPolicyAccess(parsePolicyText(example.policy)); got != example.want {
			test.Errorf("publicPolicyAccess(%s) = %q, want %q", example.policy, got, example.want)
		}
	}
}
