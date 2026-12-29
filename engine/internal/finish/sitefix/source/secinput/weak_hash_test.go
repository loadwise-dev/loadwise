package secinput

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestWeakHashFix(t *testing.T) {
	builder := Builders()["weak-hash"]
	cases := []struct {
		name   string
		code   string
		target string
		want   string
	}{
		{
			name:   "single quoted md5",
			code:   "crypto.createHash('md5').update(x).digest('hex');\n",
			target: "crypto.createHash('md5')",
			want:   "crypto.createHash('sha256').update(x).digest('hex');\n",
		},
		{
			name:   "double quoted sha1",
			code:   "createHash(\"sha1\").update(x).digest(\"hex\");\n",
			target: "createHash(\"sha1\")",
			want:   "createHash(\"sha256\").update(x).digest(\"hex\");\n",
		},
		{
			name:   "uppercase sha-1",
			code:   "crypto.createHash('SHA-1').update(x);\n",
			target: "crypto.createHash('SHA-1')",
			want:   "crypto.createHash('sha256').update(x);\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sitefix.NewFile("hash.ts", "/project/hash.ts", tc.code, nil)
			offset := strings.Index(tc.code, tc.target)
			res := builder(sitefix.Input{
				Finding: jsv.NewObject(jsv.Member{Key: "ruleId", Value: "weak-hash"}),
				File:    file,
				Node:    sitefix.NodeAt(file, offset),
				Offset:  offset,
			})
			if res == nil {
				t.Fatal("expected fix result, got nil")
			}
			if !res.RequiresReview {
				t.Error("expected RequiresReview = true")
			}
			if got := sitefix.ApplyEdits(tc.code, res.Edits); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWeakHashFix_Guards(t *testing.T) {
	builder := Builders()["weak-hash"]
	cases := []struct {
		name   string
		code   string
		target string
	}{
		{
			name:   "already sha256",
			code:   "crypto.createHash('sha256').update(x);\n",
			target: "crypto.createHash('sha256')",
		},
		{
			name:   "dynamic algorithm",
			code:   "crypto.createHash(algo).update(x);\n",
			target: "crypto.createHash(algo)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sitefix.NewFile("hash.ts", "/project/hash.ts", tc.code, nil)
			offset := strings.Index(tc.code, tc.target)
			res := builder(sitefix.Input{
				Finding: jsv.NewObject(jsv.Member{Key: "ruleId", Value: "weak-hash"}),
				File:    file,
				Node:    sitefix.NodeAt(file, offset),
				Offset:  offset,
			})
			if res != nil {
				t.Fatalf("expected nil result, got %+v", res)
			}
		})
	}
}
