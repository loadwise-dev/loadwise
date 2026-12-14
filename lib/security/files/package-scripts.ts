// package.json script checks: install lifecycle scripts that download code and run it, and scripts
// that turn off TLS certificate verification.
import path from 'node:path';
import { isUnquoted, printsArguments, quoteStates } from './ci-shared.js';
import type { Substitution } from './ci-shared.js';
import { member, parseJsonValue } from './json-nodes.js';
import type { FileFinding } from '../types/file-finding.js';

const remoteCodeRule = 'package-script-remote-code';
const tlsRule = 'package-script-tls-verification-disabled';
// Scripts npm, pnpm, Yarn and Bun run on `install` in the project or on a git dependency install.
const lifecycleScripts = ['preinstall', 'install', 'postinstall', 'preprepare', 'prepare', 'postprepare'];
const downloader = /\b(?:curl|wget|iwr|irm|Invoke-WebRequest|Invoke-RestMethod)\b/i;
const interpreter = /^(?:(?:ba|z|da|k|fi)?sh|node|python[23]?|perl|ruby|pwsh|powershell|iex|Invoke-Expression)$/i;
// `sh -c "$(curl …)"`, `node -e "$(wget …)"`, `eval "$(curl …)"` and `bash <(curl …)`.
const evaluatedDownload =
  /(?:(?:(?:^|\s)-[ce]\s+|\beval\s+)["']?(?:\$\(|`)|\b(?:(?:ba|z)?sh|source|\.)\s+<\()\s*(?:[^\s()]*[\\/])?(?:curl|wget)(?:\.exe)?\b/i;
const downloadExecutable = /(?:^|[\\/])(curl|wget)(?:\.exe)?$/i;
const tlsDisabled = new RegExp(
  [
    String.raw`\bNODE_TLS_REJECT_UNAUTHORIZED\s*=\s*["']?0(?!\d)`,
    String.raw`\bstrict-?ssl(?:\s*=\s*|\s+)["']?false\b`,
    String.raw`--no-strict-ssl\b`,
    String.raw`\bhttp\.sslVerify(?:\s*=\s*|\s+)["']?false\b`,
    String.raw`\bGIT_SSL_NO_VERIFY\s*=\s*["']?(?:1|true)\b`,
    String.raw`--no-check-certificate\b`,
    String.raw`--insecure(?![\w-])`,
  ].join('|'),
  'i',
);
// curl's short -k, alone or in a flag group such as -fsSLk; case-sensitive because -K reads a config file.
const curlShortFlags = /^-[a-zA-Z]+$/;
// A > redirect of standard output; 2> and &> are other streams.
const stdoutRedirect = /(?:^|[^\d&])>/;
const teeStage = /^\s*(?:sudo\s+)?tee\b/;
const scriptReference = /\b(?:(?:npm|pnpm|bun)\s+run(?:-script)?|yarn(?:\s+run)?|pnpm)\s+([\w:.-]+)/g;
const commandSeparators = new Set([';', '&', '|', '\n']);

function isPackageManifest(file: string): boolean {
  return (file.split(/[\\/]/).at(-1) ?? '') === 'package.json';
}

const wrapperValueFlags = new Set(['-u', '--user', '--unset', '-g', '--group', '-C', '--chdir']);

function executableName(word: string): string {
  return path.win32
    .basename(word)
    .replace(/\.exe$/i, '')
    .toLowerCase();
}

function wrappedCommandIndex(words: string[]): number {
  let index = 0;
  while (index < words.length) {
    const wrapper = executableName(words[index]);
    if (wrapper !== 'sudo' && wrapper !== 'env') break;
    index++;
    while (words[index]?.startsWith('-')) {
      const option = words[index++];
      if (option === '--') break;
      if (wrapperValueFlags.has(option)) index++;
    }
    while (/^[A-Za-z_]\w*=/.test(words[index] ?? '')) index++;
  }
  return index;
}

// True when the pipeline stage is an interpreter that reads its program from standard input: no
// script file argument (`sh`, `sudo -E bash`), or an explicit `-s`, `-` or `--`.
function readsProgramFromInput(stage: string): boolean {
  const words = stage.trim().split(/\s+/);
  const index = wrappedCommandIndex(words);
  if (!interpreter.test(executableName(words[index] ?? ''))) return false;
  for (const word of words.slice(index + 1)) {
    if (word === '-s' || word === '-' || word === '--') return true;
    if (!word.startsWith('-')) return false;
  }
  return true;
}

// True when a download stage writes the response to standard output. wget saves to a file unless
// given -O-, and curl saves with -o, -O or a > redirect.
function streamsDownload(stage: string): boolean {
  if (stdoutRedirect.test(stage)) return false;
  const words = stage.trim().split(/\s+/);
  const tool = words
    .find((word) => downloadExecutable.test(word))
    ?.split(/[\\/]/)
    .at(-1)
    ?.toLowerCase();
  const toStdout = (index: number) => words[index + 1] === '-' || words[index + 1] === '/dev/stdout';
  if (tool?.startsWith('wget'))
    return words.some(
      (word, index) =>
        /^-[a-zA-Z]*O-$/.test(word) ||
        word === '--output-document=-' ||
        ((/^-[a-zA-Z]*O$/.test(word) || word === '--output-document') && toStdout(index)),
    );
  if (tool?.startsWith('curl'))
    return !words.some(
      (word, index) => (/^-[a-zA-Z]*[oO]$/.test(word) || /^--(?:output|remote-name)/.test(word)) && !toStdout(index),
    );
  return true;
}

// Pipes a download into an interpreter within one command: `curl … | sh`, `wget -O- … | sudo bash`,
// also through `|&` and `tee`, which pass the downloaded bytes on.
function runsDownloadedCode(script: string): boolean {
  if (evaluatedDownload.test(script)) return true;
  for (const command of script.replaceAll('|&', '|').split(/&&|\|\||[;&\n]/)) {
    let carriesDownload = false;
    for (const stage of command.split('|')) {
      if (carriesDownload && readsProgramFromInput(stage)) return true;
      carriesDownload = downloader.test(stage) ? streamsDownload(stage) : carriesDownload && teeStage.test(stage);
    }
  }
  return false;
}

// Word by word, so a script repeating `curl` many times is still scanned in linear time.
function runsInsecureCurl(script: string): boolean {
  for (const command of script.split(/[|;&\n]/)) {
    const words = command.trim().split(/\s+/);
    const curl = words.findIndex((word) => downloadExecutable.exec(word)?.[1].toLowerCase() === 'curl');
    if (curl >= 0 && words.slice(curl + 1).some((word) => word.includes('k') && curlShortFlags.test(word))) return true;
  }
  return false;
}

function redirectsOutput(script: string, states: Uint8Array, start: number, end: number): boolean {
  for (let index = start; index < end; index++) if (script[index] === '>' && isUnquoted(states, index)) return true;
  return false;
}

// The script without its echo and printf commands: `echo "then run curl … | sh"` only prints the
// words. A command whose output is piped or redirected, such as `echo strict-ssl=false >> .npmrc`,
// or that holds a command substitution still acts, so it stays.
function withoutPrintedText(script: string): string {
  const substitutions: Substitution[] = [];
  const states = quoteStates(script, substitutions);
  let kept = '';
  // Later checks split commands on shell operators. Quoted and escaped ones are data.
  const masked = script.replaceAll(/[;&|\n>]/g, (separator, index) => (isUnquoted(states, index) ? separator : '_'));
  let commandStart = 0;
  let nextSubstitution = 0;
  for (let index = 0; index <= script.length; index++) {
    const atEnd = index === script.length;
    if (!atEnd && !commandSeparators.has(masked[index])) continue;
    let substitutes = false;
    for (; nextSubstitution < substitutions.length && substitutions[nextSubstitution].start < index; nextSubstitution++)
      substitutes = true;
    const command = masked.slice(commandStart, index);
    const piped = script[index] === '|' && script[index + 1] !== '|';
    const printed =
      printsArguments.test(command) && !piped && !substitutes && !redirectsOutput(script, states, commandStart, index);
    kept += (printed ? '' : command) + (atEnd ? '' : script[index]);
    commandStart = index + 1;
  }
  return kept;
}

// Lifecycle script names, plus the scripts they start with `npm run <name>` and similar, mapped to
// the lifecycle script that reaches them.
function installScripts(scripts: ReadonlyMap<string, { value: string }>): Map<string, string> {
  const reached = new Map<string, string>();
  const pending: string[] = [];
  for (const name of lifecycleScripts) {
    if (!scripts.has(name)) continue;
    reached.set(name, name);
    pending.push(name);
  }
  for (let name = pending.pop(); name !== undefined; name = pending.pop()) {
    for (const match of (scripts.get(name)?.value ?? '').matchAll(scriptReference)) {
      const target = match[1];
      if (!scripts.has(target) || reached.has(target)) continue;
      reached.set(target, reached.get(name) ?? name);
      pending.push(target);
    }
  }
  return reached;
}

function checkPackageScripts(file: string, text: string): FileFinding[] {
  const scriptsValue = member(parseJsonValue(file, text), 'scripts');
  if (scriptsValue?.kind !== 'object') return [];
  const scripts = new Map<string, { value: string; line: number; column: number }>();
  for (const [name, value] of scriptsValue.entries)
    if (value.kind === 'string') scripts.set(name, { ...value, value: withoutPrintedText(value.value) });
  const install = installScripts(scripts);
  const findings: FileFinding[] = [];
  for (const [name, { value, line, column }] of scripts) {
    const lifecycle = install.get(name);
    if (lifecycle && runsDownloadedCode(value)) {
      const via = lifecycle === name ? '' : ` through "${lifecycle}"`;
      findings.push({
        ruleId: remoteCodeRule,
        line,
        column,
        message: `The "${name}" script runs during install${via} and executes code downloaded at that moment, with no checksum or pinned version. Whoever controls the URL or the network path runs code on every machine that installs the package. Vendor the file or verify a checksum before running it.`,
      });
    }
    if (tlsDisabled.test(value) || runsInsecureCurl(value)) {
      findings.push({
        ruleId: tlsRule,
        line,
        column,
        message: `The "${name}" script turns off TLS certificate verification, so anyone on the network path can impersonate the registry or server it contacts. Trust the needed CA with NODE_EXTRA_CA_CERTS or the cafile setting instead.`,
      });
    }
  }
  return findings;
}

export { checkPackageScripts, isPackageManifest };
