package collectionanalysis

import "testing"

func count(value float64) Traced { return Bounded("r", value, 0) }

func TestBoundedOverLimitIsUnknown(t *testing.T) {
	got := Bounded("The list", 101, 0)
	if got.Size != CollectionSizeUnknown || got.Reason != "The list may exceed 100 entries" || got.Count != nil {
		t.Fatalf("unexpected %+v", got)
	}
}

func TestBoundedKeepsSelfReferencesOnlyWhenNonZero(t *testing.T) {
	if got := Bounded("r", 3, 0); got.SelfReferences != 0 || *got.Count != 3 {
		t.Fatalf("unexpected %+v", got)
	}
	if got := Bounded("r", 3, 2); got.SelfReferences != 2 {
		t.Fatalf("unexpected %+v", got)
	}
}

func TestSumProductCombine(t *testing.T) {
	parts := []Traced{count(3), count(4)}
	if got := *Sum(parts).Count; got != 7 {
		t.Fatalf("sum %v", got)
	}
	if got := *Product(parts).Count; got != 12 {
		t.Fatalf("product %v", got)
	}
	if got := *Combine(parts).Count; got != 4 {
		t.Fatalf("combine %v", got)
	}
	if got := Product([]Traced{count(20), count(20)}); got.Size != CollectionSizeUnknown {
		t.Fatalf("product over limit %+v", got)
	}
}

func TestMergeFallsBackToWidestNonBounded(t *testing.T) {
	large := Large("db", CollectionSourceDatabase)
	got := Sum([]Traced{count(1), large, UNKNOWN})
	if got.Size != CollectionSizeLarge || got.Source != CollectionSourceDatabase {
		t.Fatalf("unexpected %+v", got)
	}
	if got := Combine(nil); got.Size != CollectionSizeUnknown || got.Reason != "origin not traced" {
		t.Fatalf("empty %+v", got)
	}
}

func TestBoundedMissingCountCountsAsLimit(t *testing.T) {
	part := Traced{CollectionProvenance: CollectionProvenance{Size: CollectionSizeBounded, Reason: "r"}}
	if got := Sum([]Traced{part, count(1)}); got.Size != CollectionSizeUnknown {
		t.Fatalf("unexpected %+v", got)
	}
}
