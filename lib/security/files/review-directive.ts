import * as ts from 'typescript';
import { withSyntax } from '../../shared/analysis/compiler.js';
import { reviewedReason as sourceReview } from '../../performance/analysis/review-context.js';
import { isJenkinsfile } from './jenkinsfile.js';
import { isTerraformFile } from './terraform.js';
// `# loadwise-reviewed <rule-id> -- reason` on the line above a finding, or at the end of its line,
// for the files whose comments start with # (env files, Dockerfiles, compose files). Jenkinsfiles
// (Groovy) and Terraform files also accept `//` comments.
const hashDirective = /#[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S[^\r\n]*)$/;
const hashOrSlashDirective = /(?:#|\/\/)[\t ]+loadwise-reviewed[\t ]+([a-z][a-z0-9-]*)[\t ]+--[\t ]+(\S[^\r\n]*)$/;
const hashComment = /^[\t ]*#/;
const hashOrSlashComment = /^[\t ]*(?:#|\/\/)/;

interface CommentSyntax {
  directive: RegExp;
  standaloneComment: RegExp;
}

const hashComments: CommentSyntax = { directive: hashDirective, standaloneComment: hashComment };
const hashOrSlashComments: CommentSyntax = { directive: hashOrSlashDirective, standaloneComment: hashOrSlashComment };

function insideQuotedValue(line: string, end: number, slashComments: boolean) {
  let quote: string | undefined;
  for (let index = 0; index < end; index++) {
    const character = line[index];
    if (quote) {
      if (character === '\\') index++;
      else if (character === quote) quote = undefined;
    } else if (character === '"' || character === "'") quote = character;
    else if (character === '#' || (slashComments && character === '/' && line[index + 1] === '/')) break;
  }
  return quote !== undefined;
}

function directiveFor(line: string | undefined, ruleId: string, { directive }: CommentSyntax) {
  if (line === undefined) return;
  const match = directive.exec(line);
  if (match && insideQuotedValue(line, match.index, directive === hashOrSlashDirective)) return;
  return match?.[1] === ruleId ? match[2].trimEnd() : undefined;
}

// `lines` are the file's lines; `lineNumber` is 1-based. Returns the contextual reason or
// undefined.
function reviewedReason(lines: readonly string[], lineNumber: number, ruleId: string, syntax = hashComments) {
  const previous = lines[lineNumber - 2];
  const reason =
    (previous !== undefined && syntax.standaloneComment.test(previous)
      ? directiveFor(previous, ruleId, syntax)
      : undefined) ?? directiveFor(lines[lineNumber - 1], ruleId, syntax);
  return reason && 'Reviewed in source: ' + reason;
}

// The reviewed reason of one finding, looked up by its line and rule id.
type ReviewLookup = (finding: { line: number; ruleId: string }) => string | undefined;

function fileReviewReason(file: string, text: string): ReviewLookup | undefined {
  if (!text.includes('loadwise-reviewed')) return;
  if (/\.[cm]?[jt]sx?$/i.test(file)) {
    const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
    return ({ line, ruleId }) => withSyntax(ts, () => sourceReview(source, line - 1, ruleId));
  }
  const lines = text.split(/\r?\n/);
  const syntax = isJenkinsfile(file) || isTerraformFile(file) ? hashOrSlashComments : hashComments;
  return ({ line, ruleId }) => reviewedReason(lines, line, ruleId, syntax);
}

export { reviewedReason, fileReviewReason };
