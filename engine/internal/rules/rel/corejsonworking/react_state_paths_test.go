package corejsonworking

import (
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

func pathOf(entries *jskit.Set[CaseValue], facts ...any) *Path {
	return &Path{Facts: jskit.NewSet(facts...), Entries: entries}
}

func TestJoinPathsSharesEqualEntrySets(t *testing.T) {
	shared := jskit.NewSet(CaseValue{Kind: CaseValueString, String: "a"})
	joined := JoinPaths([]*Path{pathOf(shared, "x"), pathOf(shared, "y")})
	if joined.Entries != shared {
		t.Fatal("paths that share one entry set should keep sharing it")
	}
	facts := joined.Facts.Values()
	if len(facts) != 2 || facts[0] != "x" || facts[1] != "y" {
		t.Fatalf("facts = %v, want [x y] in insertion order", facts)
	}
}

func TestJoinPathsMergesDistinctEntrySets(t *testing.T) {
	first := jskit.NewSet(CaseValue{Kind: CaseValueNumber, Number: 1})
	second := jskit.NewSet(CaseValue{Kind: CaseValueNumber, Number: 2}, CaseValue{Kind: CaseValueNumber, Number: 1})
	joined := JoinPaths([]*Path{pathOf(first), pathOf(second)})
	if joined.Entries == first || joined.Entries == second {
		t.Fatal("merged entries must be a new set")
	}
	values := joined.Entries.Values()
	if len(values) != 2 || values[0].Number != 1 || values[1].Number != 2 {
		t.Fatalf("entries = %v, want 1 then 2", values)
	}
}

func TestAddExitJoinsAndMergesCarry(t *testing.T) {
	exits := NoExits(nil)
	jump := Jump{Kind: JumpReturn}
	entries := jskit.NewSet[CaseValue]()
	first := pathOf(entries, "x")
	first.Carry = []*ContinueCarry{{}}
	second := pathOf(entries, "y")
	second.Carry = []*ContinueCarry{{}, {}}
	AddExit(exits, jump, first)
	AddExit(exits, jump, second)
	taken := TakeExit(exits, jump)
	if taken == nil || len(taken.Carry) != 3 {
		t.Fatalf("carry = %v, want the two arriving carries after the waiting one", taken)
	}
	if TakeExit(exits, jump) != nil {
		t.Fatal("a taken exit is gone")
	}
}

func TestExitPathsOrderIsBreakContinueReturnThrow(t *testing.T) {
	exits := NoExits(nil)
	entries := jskit.NewSet[CaseValue]()
	AddExit(exits, Jump{Kind: JumpThrow}, pathOf(entries, "throw"))
	AddExit(exits, Jump{Kind: JumpReturn}, pathOf(entries, "return"))
	AddExit(exits, Jump{Kind: JumpBreak}, pathOf(entries, "break"))
	paths := ExitPaths(exits)
	got := []any{}
	for _, path := range paths {
		got = append(got, path.Facts.Values()[0])
	}
	if len(got) != 3 || got[0] != "break" || got[1] != "return" || got[2] != "throw" {
		t.Fatalf("exit order = %v", got)
	}
}
