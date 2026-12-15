// A scan that stopped the taint engine at one of its bounds says so once, after the scan, so a user
// knows a flow may have been missed.
import { noteOnce } from '../shared/reporting/coverage-notes.js';
import { takeTaintLimitNote } from './taint/limits.js';

const TAINT_LIMITS_NOTE_KEY = 'taint-limits';

// Called once when a source scan ends; the counts start over so the next scan starts clean.
function noteTaintLimits() {
  const note = takeTaintLimitNote();
  if (!note) return;
  noteOnce(TAINT_LIMITS_NOTE_KEY, note.message);
  return note.coverage;
}

export { noteTaintLimits };
export { withTaintLimits } from './taint/limits.js';
