// The tables the text reports read: which maintainability findings accept a `// loadwise-reviewed` comment (the
// changed-lines report prints a dismiss line only for those).
import fixedTables from './fixed-tables.json' with { type: 'json' };

export default () => fixedTables.text;
