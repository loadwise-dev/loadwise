import { diffLines, labelledLines } from '../fix/fix-terminal.js';
import path from 'node:path';
import { exampleFor } from '../../editor/reliability-examples.js';
import { exampleFor as securityExample } from '../../editor/security-examples.js';
import { exampleFor as accessibilityExample } from '../../editor/accessibility-examples.js';
import { formatImpact } from './impact-text.js';
import { hotPathLabel } from './hot-path.js';
import type { Finding, FindingFix } from '../types.js';
import { findingReason, groupByReason } from './reason-groups.js';

interface FindingExample {
  language: string;
  code: string;
  note?: string;
}

type PrintLine = (line: string) => void;

// Terminal output stays scannable; the full example is always in the JSON report.
const maxFixLines = 8;
const exampleLanguages: Record<string, string> = {
  js: 'javascript',
  cjs: 'javascript',
  mjs: 'javascript',
  jsx: 'javascriptreact',
  ts: 'typescript',
  mts: 'typescript',
  cts: 'typescript',
  tsx: 'typescriptreact',
  html: 'html',
  htm: 'html',
  vue: 'vue',
  svelte: 'svelte',
  py: 'python',
  go: 'go',
  java: 'java',
  cs: 'csharp',
  rs: 'rust',
  php: 'php',
  rb: 'ruby',
  kt: 'kotlin',
  kts: 'kotlin',
};

function attachExample(finding: Finding): void {
  if (finding.example || typeof finding.file !== 'string') return;
  const languageId = exampleLanguages[path.extname(finding.file).slice(1).toLowerCase()];
  const example =
    languageId &&
    (exampleFor(finding.ruleId, languageId, finding.message) ??
      securityExample(finding.ruleId, languageId) ??
      accessibilityExample(finding.ruleId, languageId));
  if (!example) return;
  const note = example.note ?? example.review;
  finding.example = { language: example.language, code: example.code, ...(note && { note }) };
}

function exampleLines(code: string): string[] {
  const lines = code.split('\n', maxFixLines + 1);
  const shown = lines.length > maxFixLines ? [...lines.slice(0, maxFixLines - 1), '...'] : lines;
  return ['  Example (generic, adapt it to this code):', ...shown.map((line) => '    ' + line)];
}

function appendFixLines(lines: string[], fix: FindingFix): void {
  for (const change of fix.changes) {
    if (change.create) {
      lines.push(`  Fix (${change.file}, new file):`);
      for (const line of change.after.split('\n')) lines.push('    + ' + line);
    } else {
      lines.push(`  Fix (${change.file}:${change.line}):`);
      for (const line of diffLines(change.before, change.after)) lines.push(line);
    }
  }
  if (fix.note) for (const line of labelledLines('Note', fix.note)) lines.push(line);
}

// The id lets a reader apply or discuss one finding: `--fix --only <id>`.
function findingLabel({ ruleId, id }: Pick<Finding, 'ruleId' | 'id'>): string {
  return id ? `[${ruleId} #${id}]` : `[${ruleId}]`;
}

// A maintainability finding carries a before and after comparison instead of one piece of code.
const hasExampleCode = ({ example }: Finding): boolean =>
  typeof example === 'object' && example !== null && 'code' in example;

// A suggestion is already the exact change for this site and is spelled out in the message.
const needsExample = (finding: Finding): finding is Finding & { example: FindingExample } =>
  !finding.fix && hasExampleCode(finding) && !finding.suggestion;

function findingDetailLines(finding: Finding, { example = true } = {}): string[] {
  const lines: string[] = [];
  const impact = formatImpact(finding.impact);
  if (impact) lines.push('  ' + impact);
  const hotPath = hotPathLabel(finding);
  if (hotPath) lines.push(`  Hot path: ${hotPath} (${finding.hotPath?.reason})`);
  if (finding.confidence === 'confirmed' && finding.confidenceReason && !finding.contextualReason)
    lines.push(`  Confirmed: ${finding.confidenceReason}`);
  if (finding.fix) appendFixLines(lines, finding.fix);
  else if (example && needsExample(finding)) lines.push(...exampleLines(finding.example.code));
  return lines;
}

function location({ file, line, column }: Finding): string {
  if (!file) return 'Project';
  if (!line) return file;
  return column ? `${file}:${line}:${column}` : `${file}:${line}`;
}

function findingDescription({ impactLevel, message, contextualReason }: Finding): string {
  const impact = impactLevel ? ' ' + impactLevel : '';
  const context = contextualReason ? ` (${contextualReason})` : '';
  return `${impact}: ${message}${context}`;
}

function printSingleFinding(finding: Finding, fixCommand: string | undefined, print: PrintLine): void {
  print(`${location(finding)} ${findingLabel(finding)}${findingDescription(finding)}`);
  for (const detail of findingDetailLines(finding)) print(detail);
  if (finding.fix?.requiresReview && fixCommand && finding.id) {
    print(`  After individual review: ${fixCommand} --fix --only ${finding.id}`);
  }
}

// The shared reason once, then each location with its own details one level further in, and the
// rule's generic example once.
function printFindingGroup(group: Finding[], fixCommand: string | undefined, print: PrintLine): void {
  const [first] = group;
  print(`[${first.ruleId}]${findingDescription(first)} (${group.length} findings)`);
  for (const finding of group) {
    print(`  ${location(finding)}${finding.id ? ' #' + finding.id : ''}`);
    for (const detail of findingDetailLines(finding, { example: false })) print('  ' + detail);
    if (finding.fix?.requiresReview && fixCommand && finding.id) {
      print(`    After individual review: ${fixCommand} --fix --only ${finding.id}`);
    }
  }
  const withExample = group.find(needsExample);
  if (withExample) for (const line of exampleLines(withExample.example.code)) print(line);
}

// The findings of a text report, each reason printed once for the findings that share it.
function printFindings(findings: Finding[], fixCommand: string | undefined, print: PrintLine): void {
  for (const group of groupByReason(findings, findingReason)) {
    if (group.length === 1) printSingleFinding(group[0], fixCommand, print);
    else printFindingGroup(group, fixCommand, print);
  }
}

export { attachExample, diffLines, findingDetailLines, findingLabel, printFindings };
