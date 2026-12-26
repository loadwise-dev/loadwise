import { splitRows } from './fix-presentation-rows.js';
import { fixRationaleByRule } from './fix-rationales.js';
import { wrapWords } from './fix-terminal.js';
import type { Finding, FindingFix, FixChange } from '../types.js';
import type { ChangedRowRange, RuleDescriptions } from '../types/fix-presentation.js';

// Prettier leaves comments as written, so the why-comment is wrapped here to stay readable beside
// the code.
const commentLineWidth = 80;

function firstSentence(text: string): string {
  const flat = text.replaceAll(/\s+/g, ' ').trim();
  return /^.+?[.!?](?=\s|$)/.exec(flat)?.[0] ?? flat;
}

// `text` as `//` lines, joined by `\n`, the first starting `// Loadwise <rule-id>:`.
function formatComment(ruleId: string, text: string): string {
  return wrapWords(`Loadwise ${ruleId}: ${text}`, commentLineWidth - '// '.length)
    .map((line) => '// ' + line)
    .join('\n');
}

// The hunk's text without the why-comment, for limits that measure the code. Only a whole run of
// the comment's lines is removed, so a project comment that matches one wrapped line stays.
function withoutComment(text: string, comment: string | undefined): string {
  if (!comment) return text;
  const bom = text.startsWith('\uFEFF') ? '\uFEFF' : '';
  const commentLines = comment.split('\n');
  const lines = text.slice(bom.length).split('\n');
  const kept: string[] = [];
  for (let index = 0; index < lines.length; index++) {
    const isComment = commentLines.every(
      (commentLine: string, offset: number) => lines[index + offset]?.trim() === commentLine,
    );
    if (isComment) index += commentLines.length - 1;
    else kept.push(lines[index]);
  }
  return bom + kept.join('\n');
}

interface WhyCommentTools {
  ruleWhy(ruleId: string): string | undefined;
  whyComment(ruleId: string): string | undefined;
  rememberCommentRow(fix: FindingFix, file: string, row: number): void;
  dropConflictingComments(findings: Finding[]): void;
  withoutWhyComment(fix: FindingFix, ruleId: string): FindingFix;
  withoutWhyComment(fix: FindingFix | undefined, ruleId: string): FindingFix | undefined;
}

function createWhyCommentTools({
  checkerFor,
}: {
  checkerFor: (ruleId: string) => RuleDescriptions | undefined;
}): WhyCommentTools {
  const commentByRule = new Map<string, string | undefined>();
  // The file and original row each built fix's why-comment goes above, so fixes that share it can
  // be found.
  const commentAnchors = new WeakMap<FindingFix, Array<{ file: string; row: number }>>();

  // Why a fix for the rule changed the code: its fix rationale, which describes the code after the
  // fix, or else the first sentence of the rule's description. Both are site-neutral, unlike the
  // example note, which names the example's variables rather than the fixed code's.
  function ruleWhy(ruleId: string): string | undefined {
    if (Object.hasOwn(fixRationaleByRule, ruleId)) return fixRationaleByRule[ruleId];
    return firstSentence(checkerFor(ruleId)?.descriptionByRule[ruleId] ?? '') || undefined;
  }

  // The rule's why as a comment, the same for every fix of the rule.
  function whyComment(ruleId: string): string | undefined {
    if (commentByRule.has(ruleId)) return commentByRule.get(ruleId);
    const why = ruleWhy(ruleId);
    const comment = why ? formatComment(ruleId, why) : undefined;
    // loadwise-reviewed unbounded-module-cache -- The keys are rule ids, a fixed set shipped with Loadwise, so the cache cannot grow past it.
    commentByRule.set(ruleId, comment);
    return comment;
  }

  function rememberCommentRow(fix: FindingFix, file: string, row: number): void {
    const anchors = commentAnchors.get(fix) ?? [];
    anchors.push({ file, row });
    commentAnchors.set(fix, anchors);
  }

  // `--no-comments`: the fix as it would be built without its why-comment. A fix that wrote its
  // own comment for this site, such as naming the index it removed, carries that text as
  // `fix.comment`.
  function withoutWhyComment(fix: FindingFix, ruleId: string): FindingFix;
  function withoutWhyComment(fix: FindingFix | undefined, ruleId: string): FindingFix | undefined;
  function withoutWhyComment(fix: FindingFix | undefined, ruleId: string): FindingFix | undefined {
    const comment = fix?.comment ?? whyComment(ruleId);
    if (!fix || !comment) return fix;
    const changes: FixChange[] = [];
    for (const change of fix.changes) {
      if (change.create || withoutComment(change.before, comment) !== change.before) changes.push(change);
      else {
        const after = withoutComment(change.after, comment);
        if (after !== change.before) changes.push({ ...change, after });
      }
    }
    return { ...fix, changes };
  }

  // Fixes are built one finding at a time, but applied together. When a fix's comment would go
  // above a row that an earlier fix already comments with a different change, or whose code
  // another fix changes differently, applying both would overlap, so the later fix keeps its edits
  // without the comment. Identical commented changes stay, as they apply once.
  function dropConflictingComments(findings: Finding[]): void {
    const changedRows = new Map<string, ChangedRowRange[]>();
    for (const finding of findings) {
      if (!finding.fix) continue;
      for (const change of withoutWhyComment(finding.fix, finding.ruleId).changes) {
        if (change.create) continue;
        let ranges = changedRows.get(change.file);
        if (!ranges) {
          ranges = [];
          changedRows.set(change.file, ranges);
        }
        const key = JSON.stringify(change);
        ranges.push({ finding, key, start: change.line - 1, end: change.line - 1 + splitRows(change.before).length });
      }
    }
    const commentedChanges = new Map<string, Set<string>>();
    for (const finding of findings) {
      const { fix } = finding;
      const anchors = fix && commentAnchors.get(fix);
      if (!fix || !anchors?.length) continue;
      const comment = fix.comment ?? whyComment(finding.ruleId);
      const withComment = fix.changes
        .filter((change: FixChange) => withoutComment(change.after, comment) !== change.after)
        .map((change: FixChange) => JSON.stringify(change));
      const own = new Set(
        withoutWhyComment(fix, finding.ruleId).changes.map((change: FixChange) => JSON.stringify(change)),
      );
      let conflict = false;
      for (const anchor of anchors) {
        const overlapsOther = (changedRows.get(anchor.file) ?? []).some(
          (range: ChangedRowRange) =>
            range.finding !== finding && !own.has(range.key) && range.start <= anchor.row && anchor.row < range.end,
        );
        const anchorKey = anchor.file + '\0' + anchor.row;
        const earlier = commentedChanges.get(anchorKey);
        if (overlapsOther || (earlier && !withComment.every((change: string) => earlier.has(change)))) {
          conflict = true;
          break;
        }
      }
      if (conflict) {
        finding.fix = withoutWhyComment(fix, finding.ruleId);
        continue;
      }
      for (const anchor of anchors) {
        const anchorKey = anchor.file + '\0' + anchor.row;
        if (!commentedChanges.has(anchorKey)) commentedChanges.set(anchorKey, new Set(withComment));
      }
    }
  }

  return {
    ruleWhy,
    whyComment,
    rememberCommentRow,
    dropConflictingComments,
    withoutWhyComment,
  };
}

export { createWhyCommentTools, formatComment, withoutComment };
