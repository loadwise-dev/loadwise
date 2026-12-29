package secinput

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestWeakHashFix(t *testing.T) {
	sourcetest.RunSiteCases(t, "weak-hash", Builders()["weak-hash"], []sourcetest.SiteCase{
		{
			Name:          "single quoted md5",
			File:          "hash.ts",
			Code:          "crypto.createHash('md5').update(x).digest('hex');\n",
			Target:        "crypto.createHash('md5')",
			Want:          "crypto.createHash('sha256').update(x).digest('hex');\n",
			RequireReview: true,
		},
		{
			Name:          "double quoted sha1",
			File:          "hash.ts",
			Code:          "createHash(\"sha1\").update(x).digest(\"hex\");\n",
			Target:        "createHash(\"sha1\")",
			Want:          "createHash(\"sha256\").update(x).digest(\"hex\");\n",
			RequireReview: true,
		},
		{
			Name:          "uppercase sha-1",
			File:          "hash.ts",
			Code:          "crypto.createHash('SHA-1').update(x);\n",
			Target:        "crypto.createHash('SHA-1')",
			Want:          "crypto.createHash('sha256').update(x);\n",
			RequireReview: true,
		},
		{
			Name:   "already sha256",
			File:   "hash.ts",
			Code:   "crypto.createHash('sha256').update(x);\n",
			Target: "crypto.createHash('sha256')",
		},
		{
			Name:   "dynamic algorithm",
			File:   "hash.ts",
			Code:   "crypto.createHash(algo).update(x);\n",
			Target: "crypto.createHash(algo)",
		},
	})
}
