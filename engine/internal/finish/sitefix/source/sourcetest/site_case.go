package sourcetest

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

// SiteCase describes one focused site-fix builder assertion. An empty Want expects nil (guard case).
type SiteCase struct {
	Name          string
	File          string
	Code          string
	Target        string
	Want          string
	RequireReview bool
	Extra         []jsv.Member
}

// RunSiteCases runs a slice of SiteCase assertions against builder for ruleID.
func RunSiteCases(t *testing.T, ruleID string, builder sitefix.Builder, cases []SiteCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			file := sitefix.NewFile(tc.File, "/project/"+tc.File, tc.Code, nil)
			offset := strings.Index(tc.Code, tc.Target)
			if offset < 0 {
				t.Fatalf("target %q not found in %q", tc.Target, tc.Code)
			}
			finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: ruleID})
			for _, extra := range tc.Extra {
				finding.Set(extra.Key, extra.Value)
			}
			res := builder(sitefix.Input{
				Finding: finding,
				File:    file,
				Node:    sitefix.NodeAt(file, offset),
				Offset:  offset,
			})
			if tc.Want == "" {
				if res != nil {
					t.Errorf("expected nil for %q, got %+v", tc.Name, res)
				}
				return
			}
			if res == nil {
				t.Fatal("expected fix result, got nil")
			}
			if res.RequiresReview != tc.RequireReview {
				t.Errorf("RequiresReview = %v, want %v", res.RequiresReview, tc.RequireReview)
			}
			got := sitefix.ApplyEdits(tc.Code, res.Edits)
			CheckSyntax(t, tc.File, tc.Code, got)
			if got != tc.Want {
				t.Errorf("got %q, want %q", got, tc.Want)
			}
		})
	}
}
