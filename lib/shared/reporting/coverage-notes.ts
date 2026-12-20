import type { SkippedFile } from '../types.js';

const ABSENT_PATH_CODES = ['ENOENT', 'ENOTDIR'];
const reportedNotes = new Set<string>();

interface UnreadableNote {
  error: unknown;
  location: string;
  consequence: string;
  absentCodes?: readonly string[];
}

function stringProperty(value: unknown, key: string): string | undefined {
  if (typeof value !== 'object' || value === null || !(key in value)) return undefined;
  const property: unknown = Reflect.get(value, key);
  return typeof property === 'string' ? property : undefined;
}

// A path that is simply absent is expected; one that exists but cannot be read loses coverage, said
// once per cause.
function noteUnreadable({ error, location, consequence, absentCodes = [] }: UnreadableNote) {
  const code = stringProperty(error, 'code');
  if (code !== undefined && (ABSENT_PATH_CODES.includes(code) || absentCodes.includes(code))) return;
  const cause = code ?? stringProperty(error, 'name');
  noteOnce(JSON.stringify([consequence, cause]), `Note: could not read ${location} (${cause}); ${consequence}.`);
}

let heldNotes: ((key: string, message: string) => void) | undefined;

function noteOnce(key: string, message: string) {
  if (heldNotes) {
    heldNotes(key, message);
    return;
  }
  if (reportedNotes.has(key)) return;
  reportedNotes.add(key);
  console.error(message);
}

/**
 * Runs `work` with its noteOnce calls handed to `hold` instead of printed and remembered, for work whose output is
 * written later: replaying them through noteOnce then prints each where the work's output lands.
 */
function holdingNotes<Result>(hold: (key: string, message: string) => void, work: () => Result): Result {
  const previous = heldNotes;
  heldNotes = hold;
  try {
    return work();
  } finally {
    heldNotes = previous;
  }
}

function resetCoverageNotes() {
  reportedNotes.clear();
}

interface SkippedIndex {
  keys: Set<string>;
  size: number;
  last: SkippedFile | undefined;
}

// The file and reason pairs each list holds, so recording one is a lookup instead of a scan of the
// list. Other code appends to and splices the same lists, so the index catches up with appended
// entries and is rebuilt when the list no longer starts with the entries it saw.
const skippedIndexes = new WeakMap<SkippedFile[], SkippedIndex>();

function skippedKey({ file, reason }: SkippedFile): string {
  return JSON.stringify([file, reason]);
}

function skippedKeys(skippedFiles: SkippedFile[]): Set<string> {
  let index = skippedIndexes.get(skippedFiles);
  if (!index || index.size > skippedFiles.length || skippedFiles[index.size - 1] !== index.last) {
    index = { keys: new Set(), size: 0, last: undefined };
    skippedIndexes.set(skippedFiles, index);
  }
  for (const skipped of skippedFiles.slice(index.size)) index.keys.add(skippedKey(skipped));
  index.size = skippedFiles.length;
  index.last = skippedFiles.at(-1);
  return index.keys;
}

function isSkippedFileRecorded(skippedFiles: SkippedFile[], skipped: SkippedFile): boolean {
  return skippedKeys(skippedFiles).has(skippedKey(skipped));
}

// A skipped file is coverage the report lacks, so it is listed once and the run can never look like
// a pass.
export function recordSkippedFile(skippedFiles: SkippedFile[], { file, reason }: SkippedFile, note: string): void {
  if (isSkippedFileRecorded(skippedFiles, { file, reason })) return;
  skippedFiles.push({ file, reason });
  console.error('Note: ' + note);
}

export { holdingNotes, isSkippedFileRecorded, noteOnce, noteUnreadable, resetCoverageNotes };
