// The maintainability site-fix tables: every rule that had a fix builder, in registry order, so the Go finisher knows
// which findings have no builder of its own.
import fixedTables from './fixed-tables.json' with { type: 'json' };

export default () => fixedTables.maint;
