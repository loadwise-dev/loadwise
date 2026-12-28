import type { FixableFinding, RefusedFinding } from '../types/fix-run.js';

// Halving finds a bad fix in a few checks, but a file where nearly every fix is bad needs up to two checks per fix.
const maxSplitChecks = 64;

type FileReasons = ReadonlyMap<string, string>;

interface TypeSplit {
  kept: FixableFinding[];
  refused: (RefusedFinding & { finding: FixableFinding })[];
}

interface TypeSplitChecks {
  /** The keys of the files a finding edits. */
  filesOf: (finding: FixableFinding) => readonly string[];
  /**
   * Why the fixes together are refused, by file key, or undefined when no file they edit can be blamed: the error is
   * in a file none of them edits, or they cannot be staged without the others.
   */
  check: (findings: readonly FixableFinding[]) => FileReasons | undefined;
}

// Findings connected by the files they edit.
interface FileGroup {
  files: Set<string>;
  members: FixableFinding[];
}

interface SplitGroup {
  files: ReadonlySet<string>;
  // The parts still to be checked, in order.
  waiting: FixableFinding[][];
}

function firstReason(files: Iterable<string>, reasons: FileReasons): string | undefined {
  for (const file of files) {
    const reason = reasons.get(file);
    if (reason !== undefined) return reason;
  }
}

function groupsSharingFiles(findings: readonly FixableFinding[], filesOf: TypeSplitChecks['filesOf']): FileGroup[] {
  let groups: FileGroup[] = [];
  for (const finding of findings) {
    const files = filesOf(finding);
    const joined = groups.filter((group) => files.some((file) => group.files.has(file)));
    const merged = {
      files: new Set([...joined.flatMap((group) => [...group.files]), ...files]),
      members: [...joined.flatMap((group) => group.members), finding],
    };
    groups = [...groups.filter((group) => !joined.includes(group)), merged];
  }
  return groups;
}

/** Both halves of the list, or the list itself when it has a single item. */
export function halves<Item>(items: readonly Item[]): Item[][] {
  const middle = Math.ceil(items.length / 2);
  return [items.slice(0, middle), items.slice(middle)].filter((half) => half.length > 0);
}

/**
 * Splits the list in two once for each bit of the item index. Any two items differ in some bit, so for each of them
 * there is a part that holds it without the other.
 */
function separatingParts<Item>(items: readonly Item[]): Item[][] {
  const parts: Item[][] = [];
  for (let bit = 1; bit === 1 || bit < items.length; bit *= 2) {
    parts.push(items.filter((_, index) => index & bit));
    parts.push(items.filter((_, index) => !(index & bit)));
  }
  return parts;
}

/**
 * Files are checked together, so a refused fix may have the error of a fix in another refused file. Apart from that fix
 * its own file is clean, or the error shows in a file that no fix of the part edits.
 */
function eachCausesAnError(
  part: readonly FixableFinding[],
  reasons: FileReasons | undefined,
  filesOf: TypeSplitChecks['filesOf'],
): boolean {
  const partFiles = new Set(part.flatMap(filesOf));
  if (!reasons || [...reasons.keys()].some((file) => !partFiles.has(file))) return false;
  return part.every((finding) => firstReason(filesOf(finding), reasons) !== undefined);
}

/**
 * The type check refuses a file as a whole. This finds the fixes that cause the errors, so the others in the file can
 * still be applied. Each check covers one part of every refused file, so many files cost about as many checks as the
 * one with the most fixes. Returns undefined when an error may not be caused by a fix in the file that has it.
 */
export function splitByTypeErrors(
  findings: readonly FixableFinding[],
  refusals: FileReasons,
  { filesOf, check }: TypeSplitChecks,
): TypeSplit | undefined {
  const blocked = findings.filter((finding) => firstReason(filesOf(finding), refusals) !== undefined);
  const accepted = new Set(findings);
  for (const finding of blocked) accepted.delete(finding);
  // With no fix left in the refused files, a remaining error comes from an edit to another file.
  if (accepted.size && check([...accepted])?.size !== 0) return undefined;

  const refused: TypeSplit['refused'] = [];
  const groups: SplitGroup[] = [];
  const fileGroups = groupsSharingFiles(blocked, filesOf);
  for (const { files, members } of fileGroups) {
    const reason = firstReason(files, refusals);
    if (members.length === 1 && reason !== undefined) refused.push({ finding: members[0], reason });
    else groups.push({ files, waiting: halves(members) });
  }

  function settle(group: SplitGroup, reasons: FileReasons): void {
    const part = group.waiting.shift() ?? [];
    const reason = firstReason(group.files, reasons);
    if (reason === undefined) for (const finding of part) accepted.add(finding);
    else if (part.length === 1) refused.push({ finding: part[0], reason });
    else group.waiting.unshift(...halves(part));
  }

  function checkWithAccepted(part: readonly FixableFinding[]): FileReasons | undefined {
    const trial = new Set([...accepted, ...part]);
    return check(findings.filter((finding) => trial.has(finding)));
  }

  let checks = 0;
  for (; checks < maxSplitChecks; checks++) {
    const active = groups.filter(({ waiting }) => waiting.length);
    if (!active.length) break;
    const reasons = checkWithAccepted(active.flatMap(({ waiting }) => waiting[0]));
    if (!reasons || [...reasons.keys()].some((file) => !active.some(({ files }) => files.has(file)))) return undefined;
    for (const group of active) settle(group, reasons);
  }
  if (fileGroups.length > 1) {
    // Two fixes accepted in the same round can still fail together, and later fixes were then blamed for their error.
    if (checks < maxSplitChecks && checkWithAccepted([])?.size !== 0) return undefined;
    // The parts divide whole groups, so a fix that causes an error in the files of another group is checked without the
    // fixes of that group, which could have the same error themselves.
    const refusedFindings = new Set(refused.map(({ finding }) => finding));
    const refusedGroups = fileGroups.map(({ members }) => members.filter((finding) => refusedFindings.has(finding)));
    const parts = separatingParts(refusedGroups)
      .map((part) => part.flat())
      .slice(0, maxSplitChecks - checks);
    if (!parts.every((part) => eachCausesAnError(part, checkWithAccepted(part), filesOf))) return undefined;
  }
  for (const finding of groups.flatMap(({ waiting }) => waiting.flat())) {
    const reason = `${finding.fix.changes[0].file}: this fix was not checked on its own, because the type check stopped after ${maxSplitChecks} tries to find the fixes that introduce type errors; select it by its id to check it alone`;
    refused.push({ finding, reason });
  }
  return refused.length ? { kept: findings.filter((finding) => accepted.has(finding)), refused } : undefined;
}
