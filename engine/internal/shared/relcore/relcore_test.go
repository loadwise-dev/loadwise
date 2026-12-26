package relcore

import "testing"

func TestIsTypeormPackage(t *testing.T) {
	cases := map[string]bool{
		"":                 false,
		"typeorm":          true,
		"@n8n/typeorm":     true,
		"@nestjs/typeorm":  false,
		"typeorm/browser":  false,
		"@a/b/typeorm":     false,
		"typeorm-extended": false,
	}
	for name, want := range cases {
		if got := IsTypeormPackage(name); got != want {
			t.Errorf("IsTypeormPackage(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestMikroOrmPackagePattern(t *testing.T) {
	cases := map[string]bool{
		"@mikro-orm/core":                    true,
		"@mikro-orm/":                        false,
		"@medusajs/framework/mikro-orm":      true,
		"@medusajs/framework/mikro-orm/knex": true,
		"@medusajs/framework/mikro-ormx":     false,
		"@mikro-orm/core\nx":                 false,
		"mikro-orm":                          false,
	}
	for specifier, want := range cases {
		if got := mikroOrmPackage.Test(specifier); got != want {
			t.Errorf("mikroOrmPackage.Test(%q) = %v, want %v", specifier, got, want)
		}
	}
}

func TestBaseName(t *testing.T) {
	cases := map[string]string{
		"/a/b/package.json":  "package.json",
		"package.json":       "package.json",
		"/a/b/package.json/": "package.json",
		"/a/b/":              "b",
	}
	for filename, want := range cases {
		if got := baseName(filename); got != want {
			t.Errorf("baseName(%q) = %q, want %q", filename, got, want)
		}
	}
}
