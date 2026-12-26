package requestforgeryrootcookie

import "testing"

func TestUrlCanParseHttpsAuthority(t *testing.T) {
	cases := map[string]bool{
		"localhost:3000":      true,
		"example.com:443":     true,
		"example.com:65535":   true,
		"example.com:65536":   false,
		"example.com:0080":    true,
		"my_host.internal:1":  true,
		"1.2.3.4:80":          true,
		"999.1.1.1:80":        false,
		"1.2.3.4.5:80":        false,
		"0x7f.1:80":           true,
		"08.1.1.1:80":         false,
		"256:80":              true,
		"4294967296:80":       false,
		"[::1]:8080":          true,
		"[::]:8080":           true,
		"[:]:8080":            false,
		"[1:2:3:4:5:6:7:8]:1": true,
		"xn--:80":             false,
		"a.b.1:80":            false,
		"a.b.1x:80":           true,
	}
	for authority, expected := range cases {
		if got := urlCanParseHttpsAuthority(authority); got != expected {
			t.Errorf("urlCanParseHttpsAuthority(%q) = %v, want %v", authority, got, expected)
		}
	}
}

func TestHostWithPortPattern(t *testing.T) {
	cases := map[string]bool{
		"localhost:3000": true,
		"[::1]:80":       true,
		"[::1]":          false,
		"host:":          false,
		"host:80\n":      false,
		"ho st:80":       false,
	}
	for text, expected := range cases {
		if got := hostWithPortPattern.Test(text); got != expected {
			t.Errorf("hostWithPortPattern.Test(%q) = %v, want %v", text, got, expected)
		}
	}
}

func TestPlainPath(t *testing.T) {
	cases := map[string]bool{
		"/":          true,
		"/api/v1":    true,
		"/a~b-c.d_e": true,
		"/api/:id":   false,
		"api":        false,
		"/a\n":       false,
	}
	for text, expected := range cases {
		if got := plainPath.Test(text); got != expected {
			t.Errorf("plainPath.Test(%q) = %v, want %v", text, got, expected)
		}
	}
}

func TestMountPrefixOf(t *testing.T) {
	cases := map[string]string{"/": "/", "": "/", "/api/": "/api", "/api": "/api", "//": "/"}
	for text, expected := range cases {
		if got := mountPrefixOf(text); got != expected {
			t.Errorf("mountPrefixOf(%q) = %q, want %q", text, got, expected)
		}
	}
}

func TestMatchesPrefix(t *testing.T) {
	cases := []struct {
		path, prefix string
		expected     bool
	}{
		{"/anything", "/", true},
		{"/api", "/api", true},
		{"/api/users", "/api", true},
		{"/apis", "/api", false},
		{"/ap", "/api", false},
	}
	for _, c := range cases {
		if got := matchesPrefix(c.path, c.prefix); got != c.expected {
			t.Errorf("matchesPrefix(%q, %q) = %v, want %v", c.path, c.prefix, got, c.expected)
		}
	}
}

func TestBaseWriteName(t *testing.T) {
	cases := map[string]string{"writeFileSync": "writeFile", "writeFile": "writeFile", "Sync": "", "open": "open"}
	for name, expected := range cases {
		if got := baseWriteName(name); got != expected {
			t.Errorf("baseWriteName(%q) = %q, want %q", name, got, expected)
		}
	}
}

func TestWriteFlagsPattern(t *testing.T) {
	cases := map[string]bool{"w": true, "wx": true, "a+": true, "r+": true, "rs+": true, "r": false, "rs": false, "x": false}
	for flags, expected := range cases {
		if got := writeFlagsPattern.Test(flags); got != expected {
			t.Errorf("writeFlagsPattern.Test(%q) = %v, want %v", flags, got, expected)
		}
	}
}

func TestProtocolFromPrefix(t *testing.T) {
	cases := map[string]transport{"https://a": transportHttps, "HTTP://a": transportHttp, "http:/a": "", "ftp://a": ""}
	for text, expected := range cases {
		got, ok := protocolFromPrefix(text)
		if got != expected || ok != (expected != "") {
			t.Errorf("protocolFromPrefix(%q) = %q, %v", text, got, ok)
		}
	}
}
