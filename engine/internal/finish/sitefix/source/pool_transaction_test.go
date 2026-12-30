package source

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestPoolTransactionRequiresCompletion(t *testing.T) {
	const begin = "await pool.query('BEGIN');"
	const commit = "await pool.query('COMMIT');"
	const rollback = "await pool.query('ROLLBACK');"
	const straight = begin + " " + commit
	for _, example := range []struct {
		name, body string
		ok         bool
	}{
		{"straight line", straight, true},
		{"nested function returns", begin + " rows.map(row => { return row.id; }); " + commit, true},
		{"explicit rollback", "try { " + straight + " } catch (err) { " + rollback + " throw err; }", true},
		{"multiline rollback", "try {\n    " + begin + "\n    await pool.query('DELETE FROM users WHERE id = $1', [id]);\n    " + commit + "\n  } catch (err) {\n    " + rollback + "\n    throw err;\n  }", true},
		{"early return", begin + " if (skip) return; " + commit, false},
		{"loop break", "while (ready) { " + begin + " if (skip) break; " + commit + " }", false},
		{"loop continue", "while (ready) { " + begin + " if (skip) continue; " + commit + " }", false},
		{"inner loop break", begin + " while (ready) { if (skip) break; } " + commit, true},
		{"conditional begin", "if (ready) " + straight, false},
		{"conditional commit", begin + " if (ready) " + commit, false},
		{"short circuit commit", begin + " ready && " + commit, false},
		{"swallowed failure", "try { " + straight + " } catch (err) { log(err); }", false},
		{"conditional rollback", "try { " + straight + " } catch (err) { if (ready) " + rollback + " }", false},
		{"failure before rollback", "try { " + straight + " } catch (err) { report(err); " + rollback + " }", false},
		{"callback commit", begin + " await pool.query('COMMIT', callback);", false},
		{"optional commit", begin + " await pool.query?.('COMMIT');", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			code := "async function run(pool) {\n  " + example.body + "\n}"
			file := sitefix.NewFile("run.ts", "/project/run.ts", code, nil)
			offset := strings.Index(code, "query(")
			result := transactionOnPool(sitefix.Input{File: file, Node: sitefix.NodeAt(file, offset), Offset: offset})
			if (result != nil) != example.ok {
				t.Fatalf("fix available = %v, want %v", result != nil, example.ok)
			}
			if result == nil {
				return
			}
			fixed := sitefix.ApplyEdits(code, result.Edits)
			if !sitefix.ValidFix(file, result.Edits) {
				t.Errorf("invalid transaction edit: %s", fixed)
			}
			if !result.RequiresReview || !strings.Contains(fixed, "client.release(discardClient)") {
				t.Errorf("missing review or discard on rollback failure: %s", fixed)
			}
			if strings.Contains(code, rollback) && (!strings.Contains(fixed, "let discardClient = true;") ||
				!strings.Contains(fixed, "await client.query('ROLLBACK'); discardClient = false;") || !strings.Contains(fixed, "throw err;")) {
				t.Errorf("a failed explicit rollback must discard the client: %s", fixed)
			}
		})
	}
}
