package source

import "testing"

func TestPoolTransactionConditionalAlias(t *testing.T) {
	for _, sample := range []struct {
		name, before, after string
		wantFix             bool
	}{
		{"conditional pool", "if (primary) active = pool;", "", false},
		{"else alias", "const value = pool; if (primary) active = secondary; else { active = value; }", "", false},
		{"block alias", "if (primary) { const value = pool; active = value; }", "", false},
		{"short circuit", "primary && (active = pool);", "", false},
		{"initializer", "const gate = primary && (active = pool);", "", false},
		{"destructure", "if (primary) ({active} = {active: pool});", "", false},
		{"renamed target", "if (primary) ({source: active} = {source: pool});", "", false},
		{"secondary destructure", "if (primary) ({active} = {active: secondary});", "await pool.end();", true},
		{"unrelated destructure", "let other; if (primary) ({active: other} = {active: pool});", "", true},
		{"initializer after commit", "", "const gate = primary && (active = pool);", true},
		{"secondary only", "const value = secondary; if (primary) active = value;", "await pool.end();", true},
		{"unrelated assignment", "let other; if (primary) other = pool;", "", true},
		{"unused closure", "const later = () => { active = pool; };", "", true},
		{"immediate closure", "(() => { active = pool; })();", "", false},
		{"named closure", "function choose() { active = pool; } choose();", "", false},
		{"hoisted closure", "choose();", "function choose() { active = pool; }", false},
		{"callback", "run(() => { active = pool; });", "", false},
		{"callback alias", "const choose = () => active = pool; const alias = choose; run(alias);", "", false},
		{"callback parameter", "const choose = value => { active = value; }; choose(pool);", "", false},
		{"callback member", "function choose(options) { active = (options.pool); } choose({pool});", "", false},
		{"unrelated parameter write", "let other; const choose = value => { other = value; }; choose(pool);", "", true},
		{"parameter after commit", "const choose = value => { active = value; };", "choose(pool);", true},
		{"unused named closure", "function choose() { active = pool; }", "", true},
		{"invoked after commit", "const later = () => { active = pool; };", "later();", true},
		{"secondary closure", "const choose = () => active = secondary; choose();", "await pool.end();", true},
		{"local assignment", "function choose() { let active; active = pool; } choose();", "", true},
		{"parameter assignment", "function choose(active) { active = pool; } choose(secondary);", "", true},
		{"after commit", "", "active = pool;", true},
		{"conditional after commit", "", "if (primary) active = pool;", true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			code := "async function transfer(pool, secondary, primary) {\n  let active = secondary;\n  " +
				sample.before + "\n  await pool.query('BEGIN');\n  await save({ pool: active });\n" +
				"  await pool.query('COMMIT');\n  " + sample.after + "\n}"
			checkPoolCaptureFix(t, code, sample.wantFix)
		})
	}
}

func TestPoolCallbackParameterIndependentOfKey(t *testing.T) {
	const before = `async function transfer(pool, secondary) {
  let active = secondary;
  const choose = value => { active = value; };
  choose(pool);
  await pool.query('BEGIN');
  await save({ connection: `
	const after = ` });
  await pool.query('COMMIT');
}`
	checkPoolCaptureFix(t, before+"active"+after, false)
	checkPoolCaptureFix(t, before+"secondary"+after, true)
}
