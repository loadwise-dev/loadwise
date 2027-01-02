package source

import "testing"

func TestPoolCallbackChoiceWithExplicitRollback(t *testing.T) {
	for _, sample := range []struct {
		value   string
		wantFix bool
	}{
		{"value ?? secondary", false},
		{"secondary || value", false},
		{"enabled && value", false},
		{"enabled ? secondary : (value ?? fallback)", false},
		{"value ? secondary : fallback", true},
		{"value && secondary", true},
		{"secondary ?? fallback", true},
	} {
		t.Run(sample.value, func(t *testing.T) {
			code := `async function transfer(pool, secondary, fallback, enabled) {
  let active = secondary;
  const choose = value => { active = ` + sample.value + `; };
  choose(pool);
  try {
    await pool.query('BEGIN');
    await save({ pool: active });
    await pool.query('COMMIT');
  } catch (error) {
    await pool.query('ROLLBACK');
    throw error;
  }
}`
			checkPoolCaptureFix(t, code, sample.wantFix)
		})
	}
}
