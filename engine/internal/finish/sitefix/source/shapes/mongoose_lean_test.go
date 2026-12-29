package shapes

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestMongooseLeanFix(t *testing.T) {
	builder := Builders()["mongoose-missing-lean"]
	cases := []struct {
		name   string
		code   string
		target string
		want   string
	}{
		{
			name:   "simple find",
			code:   "return await User.find({ active: true });\n",
			target: "User.find({ active: true })",
			want:   "return await User.find({ active: true }).lean();\n",
		},
		{
			name:   "chained sort and limit",
			code:   "return await User.find({ active: true }).sort({ createdAt: -1 }).limit(10);\n",
			target: "User.find({ active: true })",
			want:   "return await User.find({ active: true }).sort({ createdAt: -1 }).limit(10).lean();\n",
		},
		{
			name:   "inserted before exec",
			code:   "return await User.findById(id).select('name').exec();\n",
			target: "User.findById(id)",
			want:   "return await User.findById(id).select('name').lean().exec();\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sitefix.NewFile("users.ts", "/project/users.ts", tc.code, nil)
			offset := strings.Index(tc.code, tc.target)
			res := builder(sitefix.Input{
				Finding: jsv.NewObject(jsv.Member{Key: "ruleId", Value: "mongoose-missing-lean"}),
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

func TestMongooseLeanFix_Guards(t *testing.T) {
	builder := Builders()["mongoose-missing-lean"]
	cases := []struct {
		name   string
		code   string
		target string
		reason string
	}{
		{
			name:   "already has lean",
			code:   "return await User.find({ active: true }).lean();\n",
			target: "User.find({ active: true })",
		},
		{
			name:   "contextualReason present",
			code:   "return User.find({ active: true });\n",
			target: "User.find({ active: true })",
			reason: "The callback supplies a query builder. Check hydration where the query executes.",
		},
		{
			name:   "unknown chained method",
			code:   "return await User.find({ active: true }).customHelper();\n",
			target: "User.find({ active: true })",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sitefix.NewFile("users.ts", "/project/users.ts", tc.code, nil)
			offset := strings.Index(tc.code, tc.target)
			finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: "mongoose-missing-lean"})
			if tc.reason != "" {
				finding.Set("contextualReason", tc.reason)
			}
			if got := builder(sitefix.Input{
				Finding: finding,
				File:    file,
				Node:    sitefix.NodeAt(file, offset),
				Offset:  offset,
			}); got != nil {
				t.Errorf("expected nil for %q, got %+v", tc.name, got)
			}
		})
	}
}
