// `loadwise report-fp`: builds a privacy-safe, pre-filled GitHub false-positive issue URL.
// Never sends telemetry automatically and never embeds user source code or local file paths.
import { spawn } from 'node:child_process';
import { childEnvironment } from './system/child-environment.js';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { packageManifest } from './package-root.js';
import { pillarOfRule } from './rule-registry.js';

interface FpIssueOptions {
  rule: string;
  command?: string;
  expected?: string;
  note?: string;
}

const fpRepoIssuesUrl = 'https://github.com/loadwise-dev/loadwise/issues/new';
const fpUsage =
  'Usage: loadwise report-fp --rule <rule-id> [--command "<cmd>"] [--expected "<text>"] [--note "<generic reason>"] [--open]';

/** Redacts local paths, credentialed URLs, tokens, and emails before placing text in an issue URL. */
function sanitizeFpText(text: string): string {
  return (
    text
      // Remove complete assignments before path and token replacements can consume their closing quotes.
      .replaceAll(
        /\b[A-Z0-9_]*(?:KEY|TOKEN|SECRET|PASSWORD|PASS|PWD|DSN|AUTH)[A-Z0-9_]*=(?:"(?:\\[^\r\n]|[^"\\\r\n])*"?|'(?:\\[^\r\n]|[^'\\\r\n])*'?|[^\s'"]+)/gi,
        '<redacted-env>',
      )
      // Quoted paths run before the URL rule so a credentialed URL inside one cannot eat the closing quote;
      // In POSIX paths a backslash before the quote is an escaped quote; in Windows paths it is a trailing separator.
      .replaceAll(/(['"`])[A-Za-z]:\\(?:(?!\1)[^\r\n])+\1/g, '$1<redacted-path>$1')
      .replaceAll(/(['"`])\/(?:\\\1|(?!\1)[^\r\n])+\1/g, '$1<redacted-path>$1')
      .replaceAll(/(?<![a-z\d+.-])[a-z][a-z\d+.-]*:\/\/[^/\s]+@\S+/gi, '<redacted-url>')
      .replaceAll(/\bBearer\s+\S+/gi, 'Bearer <redacted-token>')
      .replaceAll(
        /\b(?:gh[pousr]_[A-Za-z0-9_]+|github_pat_[A-Za-z0-9_]+|sk-[A-Za-z0-9_-]{8,}|(?:AKIA|ASIA)[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]+|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]*)\b/g,
        '<redacted-token>',
      )
      .replaceAll(/[A-Za-z]:\\[^\s'"`]+/g, '<redacted-path>')
      .replaceAll(/(?<![:\w])\/(?:[^\s'"`/]+\/)+[^\s'"`]+/g, '<redacted-path>')
      .replaceAll(/\b(?![0-9]+\/[0-9]+)[A-Za-z0-9._-]+(?:\/[A-Za-z0-9._-]+)+\.[A-Za-z0-9]{1,10}\b/g, '<redacted-path>')
      .replaceAll(/\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b/g, '<redacted-email>')
      .replaceAll(/\s+/g, ' ')
      .trim()
      .slice(0, 400)
  );
}

/** Validates `rule` and constructs a pre-filled `.github/ISSUE_TEMPLATE/false-positive.yml` URL. */
function buildFpIssueUrl(options: FpIssueOptions): string {
  const rule = options.rule.trim();
  if (!rule || !pillarOfRule(rule)) {
    throw new Error(
      `Unknown rule "${options.rule}". Pass the rule id from the Loadwise report (for example, array-repeated-find).`,
    );
  }
  const sanitizedCommand = sanitizeFpText(options.command ?? 'npx loadwise check') || 'npx loadwise check';
  const sanitizedExpected =
    sanitizeFpText(options.expected ?? 'No warning (code is safe or intentional)') ||
    'No warning (code is safe or intentional)';
  const sanitizedNote = options.note ? sanitizeFpText(options.note) : '';
  const titleSuffix = sanitizedNote ? sanitizedNote.slice(0, 60) : 'false positive';

  const params = new URLSearchParams({
    template: 'false-positive.yml',
    title: `[FP] ${rule}: ${titleSuffix}`,
    rule,
    command: sanitizedCommand,
    expected: sanitizedExpected,
    code: '// Replace with a minimal, anonymized 5-line repro (no proprietary code, file paths, or project names)',
    why: sanitizedNote || 'Describe why this pattern is safe or intentional (without project internals).',
    version: `${packageManifest.version} (Node ${process.version}, ${process.platform})`,
  });
  return `${fpRepoIssuesUrl}?${params.toString()}`;
}

function openUrlInBrowser(url: string): void {
  const [command, args]: [string, string[]] =
    process.platform === 'win32'
      ? [
          path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'rundll32.exe'),
          ['url.dll,FileProtocolHandler', url],
        ]
      : [process.platform === 'darwin' ? '/usr/bin/open' : '/usr/bin/xdg-open', [url]];
  const child = spawn(command, args, { detached: true, stdio: 'ignore', windowsHide: true, env: childEnvironment() });
  child.on('error', (error: Error) => {
    console.error(`Could not open browser: ${error.message}`);
  });
  child.unref();
}

function runReportFp(args: readonly string[]): number {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      help: { type: 'boolean', short: 'h' },
      rule: { type: 'string' },
      command: { type: 'string' },
      expected: { type: 'string' },
      note: { type: 'string' },
      open: { type: 'boolean' },
    },
  });
  if (values.help) {
    console.log(fpUsage);
    return 0;
  }
  if (positionals.length > 0 || !values.rule) throw new Error(fpUsage);

  const url = buildFpIssueUrl({
    rule: values.rule,
    command: values.command,
    expected: values.expected,
    note: values.note,
  });

  console.log('Privacy-safe false-positive issue link (review the form for any private details before submitting):');
  console.log(url);
  if (values.open) {
    openUrlInBrowser(url);
    console.log('Opened in your default browser. Review and add a minimal anonymized snippet before submitting.');
  } else {
    console.log('Re-run with --open to launch this URL in your browser.');
  }
  return 0;
}

export { buildFpIssueUrl, runReportFp, sanitizeFpText };
