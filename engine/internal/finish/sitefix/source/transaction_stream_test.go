package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestReturnAwaitBeforeTransactionCommit(t *testing.T) {
	input := inputAt(t, "/app/read.ts", `async function read() {
		try { const rows = runner.stream(sql); await runner.commitTransaction(); return rows }
		catch (error) { await runner.rollbackTransaction(); throw error }
	}`, "return rows")
	input.Finding.Set("confidenceReason", evidence.EscapedRejection)
	if returnAwaitFix(input) != nil {
		t.Fatal("awaiting the return would leave commit before stream creation settles")
	}
	contextual := inputAt(t, "/app/guarded.ts", `async function read() {
		try {
			await runner.startTransaction();
			JSON.parse(raw);
			const rows = runner.stream(sql);
			if (started) { await runner.commitTransaction(); }
			return rows;
		} catch (error) {
			if (started) { await runner.rollbackTransaction(); }
			console.warn("could not parse input");
			throw error;
		}
	}`, "return rows")
	contextual.Finding.Set("contextualReason", "catch handles parsing errors")
	if returnAwaitFix(contextual) != nil {
		t.Fatal("a contextual finding still cannot safely await after commit")
	}
	ordinary := inputAt(t, "/app/ordinary.ts", `async function read() {
		try { const rows = readRows(); return rows }
		catch (error) { return [] }
	}`, "return rows")
	if returnAwaitFix(ordinary) == nil {
		t.Fatal("an ordinary stored promise should still offer a reviewed await edit")
	}
}
