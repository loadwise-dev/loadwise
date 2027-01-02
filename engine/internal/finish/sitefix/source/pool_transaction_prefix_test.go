package source

import "testing"

func TestPoolTransactionReceiverPath(t *testing.T) {
	for _, sample := range []struct {
		name, during string
		allow        bool
	}{
		{"wrapped", "(db.session) = next;", false},
		{"conditional", "if (rotate) db.session ??= next;", false},
		{"computed", "db['session'] = next;", false},
		{"dynamic", "db[key] = next;", false},
		{"delete", "delete db.session;", false},
		{"destructure", "({db} = next);", false},
		{"var overwrite", "var db = next;", false},
		{"var iteration", "for (var db of others) {}", false},
		{"var keys", "for (var db in others) {}", false},
		{"let iteration", "for (let db of others) { db.session = next; }", true},
		{"uninitialized var", "if (active) { var db; }", true},
		{"inner alias", "const alias = db; alias.session = next;", false},
		{"session replacement", "const session = db.session; session.pool = next;", false},
		{"session binding", "const { session } = db; session.pool = next;", false},
		{"renamed binding", "const { session: currentSession } = db; delete currentSession.pool;", false},
		{"computed binding", "const { ['session']: currentSession } = db; currentSession.pool ??= next;", false},
		{"other binding", "const { audit: session } = db; session.pool = next;", true},
		{"other binding field", "const { session } = db; session.audit = next;", true},
		{"assign root", "Object.assign(db, {session: next});", false},
		{"assign session", "Object.assign(db.session, {audit: 1}, {pool: next});", false},
		{"assign binding", "const {session} = db; Object.assign(session, {pool: next});", false},
		{"assign dynamic", "Object.assign(db.session, { [field]: next });", false},
		{"assign unknown", "Object.assign(db.session, patch);", false},
		{"assign spread", "Object.assign(db.session, { ...patch });", false},
		{"assign read", "Object.assign({}, db.session);", true},
		{"assign audit", "Object.assign(db.session, {audit: next});", true},
		{"assign different", "Object.assign(other.session, {pool: next});", true},
		{"wrapped session", "const session = (db.session); (session.pool) = next;", false},
		{"computed alias", "const session = db['session']; delete session['pool'];", false},
		{"unknown alias member", "const session = db.session; session[key] = next;", false},
		{"unrelated alias member", "const session = db.session; session.audit = next;", true},
		{"unrelated initializer", "const session = db.audit; session.pool = next;", true},
		{"unrelated receiver", "const session = other.session; session.pool = next;", true},
		{"shadowed root alias", "{ const db = other; const session = db.session; session.pool = next; }", true},
		{"session reassignment", "let session = db.session; session = next;", true},
		{"loop shadow", "for (const prior of [{ session: next }]) { prior.session = next; }", true},
		{"loop yields receiver", "for (const prior of [db]) { prior.session = next; }", false},
		{"loop shares session", "for (const prior of [{ session: db.session }]) { prior.session.pool = next; }", false},
		{"loop alias", "for (let prior = db.session; active;) { prior.pool = next; break; }", false},
		{"outer alias in loop", "for (const item of others) { prior.session = item; }", false},
		{"outer alias", "prior.session = next;", false},
		{"outer alias read", "await log(prior.session);", true},
		{"other member", "prior.audit = next;", true},
		{"shadow alias", "{ const prior = other; prior.session = next; }", true},
		{"alias reassignment", "let alias = db; alias = other;", true},
		{"switch query", "switch(kind) { case 1: const db = other; await db.session.pool.query('SELECT 1'); }", false},
		{"switch local write", "switch(kind) { case 1: const db = other; db.session = next; }", true},
		{"switch outer write", "switch(kind) { case 1: db.session = next; }", false},
		{"reachable helper", "rotate();", false},
		{"shadow query", "{ const db = next; await db.session.pool.query('SELECT 1'); }", false},
		{"loop shadow query", "for (const db of others) { await db.session.pool.query('SELECT 1'); }", false},
		{"catch shadow query", "try { await work(); } catch (db) { await db.session.pool.query('SELECT 1'); }", false},
		{"read", "if (!db.session) await warn();", true},
		{"unrelated root", "other.db.session = next;", true},
		{"unrelated property", "db['audit'] = next;", true},
		{"nested parameter", "((db) => { db.session = next; })(other);", true},
		{"nested block", "{ let db = other; db = next; }", true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			code := "async function transfer(db, next) {\n" +
				"  function rotate() { db.session = next; }\n" +
				"  const prior = db;\n" +
				"  db.session = current;\n" +
				"  await db.session.pool.query('BEGIN');\n  " + sample.during +
				"\n  await db.session.pool.query('COMMIT');\n  db = next;\n}"
			checkPoolCaptureFix(t, code, sample.allow)
		})
	}
}

func TestPoolTransactionLogKeys(t *testing.T) {
	for _, sample := range []struct {
		object string
		allow  bool
	}{
		{"{ pool: 'primary' }", true},
		{"{ pool }", false},
		{"{ pool: pool }", false},
		{"{ [pool.name]: 'primary' }", false},
	} {
		code := "async function transfer(pool: Pool) {\n  await pool.query('BEGIN');\n  log(" + sample.object +
			");\n  await pool.query('UPDATE accounts SET balance = balance + 1');\n  await pool.query('COMMIT');\n}"
		checkPoolCaptureFix(t, code, sample.allow)
	}
}

func TestPoolTransactionThisPrefix(t *testing.T) {
	checkPoolCaptureFix(t, `async function transfer() {
		const session = this.db.session;
		await this.db.session.pool.query('BEGIN');
		session.pool = other;
		await this.db.session.pool.query('COMMIT');
	}`, false)
	checkPoolCaptureFix(t, `async function transfer() {
		await this.db.pool.query('BEGIN');
		this.db = other;
		await this.db.pool.query('COMMIT');
	}`, false)
}
