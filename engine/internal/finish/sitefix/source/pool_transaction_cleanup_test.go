package source

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestPoolTransactionKeepsCleanupOutsideCheckout(t *testing.T) {
	const begin = "await pool.query('BEGIN');"
	const write = "await pool.query('UPDATE accounts SET balance = balance + 1');"
	const commit = "await pool.query('COMMIT');"
	const rollback = "await pool.query('ROLLBACK');"
	const transfer = "try { " + begin + write + commit
	const handler = " } catch (err) { " + rollback
	const rethrow = " throw err; }"
	for _, sample := range []struct {
		name, body string
		wantFix    bool
	}{
		{"rollback only", transfer + handler + " }", false},
		{"resumes cleanup", transfer + handler + " }\n  await close();", false},
		{"unbound catch", transfer + " } catch { " + rollback + " }", false},
		{"close after transaction", transfer + handler + rethrow + "\n  await close();", true},
		{"close in finally", transfer + handler + rethrow + " finally { await close(); }", false},
		{"unlock on checkout failure", transfer + handler + rethrow + " finally { unlock(); }", false},
		{"close before handler", transfer + " await close();" + handler + rethrow, false},
		{"close after rollback", transfer + handler + " await close();" + rethrow, false},
		{"nested finally after rollback", transfer + handler + " try { throw err; } finally { await close(); } }", false},
		{"throw after closing", transfer + handler + " throw await close(); }", false},
		{"destructured catch", transfer + " } catch ({message}) { " + rollback + " }", false},
		{"return from nested try", begin + " try { if (skip) return; " + write + " } finally { unlock(); } " + commit, false},
		{"nested cleanup before commit", begin + " try { " + write + " } finally { unlock(); } " + commit, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			code := "async function transfer(pool, unlock, skip) {\n  const close = () => pool.end();\n  " + sample.body + "\n}"
			file := sitefix.NewFile("transfer.ts", "/project/transfer.ts", code, nil)
			offset := strings.Index(code, "query(")
			result := transactionOnPool(sitefix.Input{File: file, Node: sitefix.NodeAt(file, offset), Offset: offset})
			if (result != nil) != sample.wantFix {
				t.Fatalf("fix available = %v, want %v", result != nil, sample.wantFix)
			}
		})
	}
}
