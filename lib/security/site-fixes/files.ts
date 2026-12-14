import { previousNumericUser } from '../files/dockerfile.js';
import { requireReview } from '../../performance/site-fixes/helpers.js';
import type { FixResult, SiteFixBuilder, SiteFixInput } from '../../shared/types.js';

function dockerfileRunsAsRootFix({ finding, text }: SiteFixInput): FixResult | undefined {
  if (text === undefined || finding.line === undefined) return;
  const lines = text.split('\n');
  const lineIndex = finding.line - 1;
  if (lineIndex < 0 || lineIndex >= lines.length) return;
  const targetLine = lines[lineIndex];
  const explicitRoot = /^(\s*USER[ \t]+)((?:root|0)(?::[a-z0-9_.-]+)?)[ \t]*\r?$/i.exec(targetLine);
  if (!explicitRoot) return;
  const user = previousNumericUser(text, finding.line);
  if (!user) return;
  const start = lines.slice(0, lineIndex).join('\n').length + (lineIndex > 0 ? 1 : 0) + explicitRoot[1].length;
  return {
    edits: [{ start, end: start + explicitRoot[2].length, text: user }],
    note: 'Restores the numeric USER selected earlier in the final stage.',
  };
}

function dockerfileAddRemoteUrlFix({ finding, text }: SiteFixInput): FixResult | undefined {
  if (text === undefined || finding.line === undefined) return;
  const lines = text.split('\n');
  const lineIndex = finding.line - 1;
  if (lineIndex < 0 || lineIndex >= lines.length) return;
  const match = /^\s*ADD\s+(https?:\/\/\S+)\s+(\S+)\s*$/i.exec(lines[lineIndex]);
  if (!match) return;
  const [, url, destination] = match;
  // curl -o needs a filename. Leave Docker expansion, quoting and escaping to the author.
  if (/(?:^|\/)\.{0,2}$/.test(destination) || /['"$`\\]/.test(match[0])) return;
  const start = lines.slice(0, lineIndex).join('\n').length + (lineIndex > 0 ? 1 : 0);
  // A CRLF file keeps the carriage return that ends the line.
  const end = start + lines[lineIndex].replace(/\r$/, '').length;
  return {
    edits: [{ start, end, text: `RUN curl -fsSL '${url}' -o '${destination}'` }],
    note: 'Replaces `ADD <url>` with `RUN curl -fsSL`; add a checksum verification step if available.',
  };
}

const builders: Record<string, SiteFixBuilder> = {
  'dockerfile-runs-as-root': requireReview(
    'Confirm the earlier UID is appropriate for runtime and can access the required files.',
    dockerfileRunsAsRootFix,
  ),
  'dockerfile-add-remote-url': requireReview(
    'Ensure `curl` is installed in the image and verify a SHA-256 checksum for the downloaded file.',
    dockerfileAddRemoteUrlFix,
  ),
};

export default builders;
