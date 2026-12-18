// Dockerfile checks. Instructions are read as logical lines, so a backslash continuation is one
// instruction.
import { existsSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { isSecretKey, isPlaceholderValue } from './secret-values.js';
import { argumentDefaults, candidateBaseStages } from './dockerfile-dynamic-base.js';
import type { FileFinding } from '../types/file-finding.js';

const dockerfileName = /^(?:.+\.)?Dockerfile(?:\..+)?$/i;
const languageSuffix = '(?:[cm]?[jt]sx?|py|rb|go|rs|java|kt|php|sh|ps1)';
// `Dockerfile.md` or `dockerfile.test.ts` is documentation or a test about a Dockerfile, and
// `Dockerfile.dockerignore` is its ignore file.
const nonDockerfileExtension = new RegExp(
  `\\.(?:md|mdx|txt|rst|adoc|html?|css|json|ya?ml|toml|ini|xml|dockerignore|(?:test|spec)\\.${languageSuffix})$`,
  'i',
);
// Multi-service repositories name per-language Dockerfiles `Dockerfile.go` or `Dockerfile.php`, while
// `dockerfile.py` can also be a script, so for these suffixes the content decides.
const languageExtension = new RegExp(`\\.${languageSuffix}$`, 'i');
// Python's `from module import name` reads as a FROM instruction.
const pythonImport = /^\S+\s+import\b/i;
const developmentName = /(?:^|[._-])(?:dev|development|test|ci|local|toolchain)(?:[._-]|$)/i;
// `dev` is not here: a folder such as dev-gateway can still hold an image that is deployed.
const developmentFolderWords = new Set([
  'test',
  'tests',
  'e2e',
  'devcontainer',
  'fake',
  'fixtures',
  'sandbox',
  'playwright',
  'scanner',
]);
const developmentReason = 'Development or test image.';
const nonRootImage = /nonroot|unprivileged|rootless/i;
// Official server images whose entrypoint starts as root only to prepare data and then drops to the
// service account for the long-running process. nginx is absent: its master process stays root.
const privilegeDroppingImage = /^(?:postgres|mysql|mariadb|mongo|redis)$/i;
const privilegeDroppingReason =
  'The official image starts as root and its entrypoint drops privileges to the service account; confirm the process does.';
// Gitpod workspace images set `USER gitpod` themselves.
const gitpodWorkspaceImage = /^gitpod\/workspace/i;
const gitpodReason = 'The Gitpod workspace base image runs as the non-root gitpod user.';
const privilegeDropTool = /\b(?:gosu|su-exec|setpriv)\b/;
const privilegeDropReason =
  'The image installs a privilege-dropping tool and has an ENTRYPOINT; confirm the entrypoint drops root before starting the service.';
const secretFile =
  /^(?:\.env(?:\..+)?|id_(?:rsa|dsa|ecdsa|ed25519)|.+\.(?:key|p12|pfx)|.*(?:priv|key|secret).*\.pem)$/i;
const templateEnvFile = /^\.env\.(?:example|sample|template|dist)$/i;
// The public-key part of a `.pem` name: `pubkey`, `jwt-public-key` or `rsa_public_key`.
const publicKeyNamePart = /(?:^|[._-])pub(?:lic)?(?:[._-]?key)?(?=[._-])/gi;
const privateNameWord = /priv|key|secret/i;
const keyValuePair = /(?<![\w.])[\d.]*([A-Za-z_][\w.]*)=("[^"]*"|'[^']*'|\S*)/g;

function baseNameOf(file: string) {
  return file.split('/').at(-1) ?? '';
}

function isInDevelopmentFolder(file: string) {
  return file
    .split('/')
    .slice(0, -1)
    .some((folder: string) =>
      folder
        .toLowerCase()
        .split(/[._-]+/)
        .some((word) => developmentFolderWords.has(word)),
    );
}

function isDockerfile(file: string) {
  const baseName = baseNameOf(file);
  return dockerfileName.test(baseName) && !nonDockerfileExtension.test(baseName);
}

// A `.pem` named as a public key holds nothing secret, unless another part of its name still says
// private, key or secret (`pubsub-sa-key.pem`, `public-key-private.pem`).
function isPublicPemFile(baseName: string) {
  if (!baseName.toLowerCase().endsWith('.pem')) return false;
  const remainder = baseName.replaceAll(publicKeyNamePart, '-');
  return remainder !== baseName && !privateNameWord.test(remainder);
}

interface DockerInstruction {
  line: number;
  name: string;
  args: string;
  // Body lines of the RUN heredocs that follow the instruction.
  heredocLines?: { line: number; text: string }[];
}

interface DockerStage {
  image: string;
  alias: string | undefined;
  line: number;
  instructions: DockerInstruction[];
}

interface HeredocDelimiter {
  name: string;
  stripTabs: boolean;
}

function heredocDelimiters(instruction: DockerInstruction): HeredocDelimiter[] {
  if (!instruction.args.includes('<<')) return [];
  const command = instruction.name === 'ONBUILD' ? instruction.args : instruction.name + ' ' + instruction.args;
  if (!/^(?:COPY|ADD|RUN)\s/i.test(command)) return [];
  const delimiters: HeredocDelimiter[] = [];
  // Inspect whole shell words: a quoted or escaped "<<EOF" argument is literal text.
  const words = command.matchAll(/(?:[^\s"'\\]|\\.|"(?:[^"\\]|\\.)*"|'[^']*')+/g);
  for (const [word] of words) {
    // BuildKit also joins a bare << operator with the following delimiter word.
    const token = /^\d*<<$/.test(word) ? word + (words.next().value?.[0] ?? '') : word;
    const marker = /^\d*<<(-?)([^<]+)$/.exec(token);
    if (!marker) continue;
    const name = marker[2].replaceAll(
      /'([^']*)'|"((?:[^"\\]|\\.)*)"|\\(.)/g,
      (_match, single: string | undefined, double: string | undefined, escaped: string | undefined) =>
        single ?? double?.replaceAll(/\\(["\\$])/g, '$1') ?? escaped ?? '',
    );
    delimiters.push({ name, stripTabs: marker[1] === '-' });
  }
  return delimiters;
}

function logicalInstructions(text: string) {
  const instructions: DockerInstruction[] = [];
  let pending: { line: number; text: string } | undefined;
  let delimiters: HeredocDelimiter[] = [];
  let nextDelimiter = 0;
  let escape = '\\';
  let readingDirectives = true;
  const finishPending = () => {
    if (!pending) return;
    const name = /^\w+/.exec(pending.text)?.[0];
    if (name) {
      const instruction: DockerInstruction = {
        line: pending.line,
        name: name.toUpperCase(),
        args: pending.text.slice(name.length).trimStart(),
      };
      delimiters = heredocDelimiters(instruction);
      if (delimiters.length && instruction.name === 'RUN') instruction.heredocLines = [];
      instructions.push(instruction);
      nextDelimiter = 0;
    }
    pending = undefined;
  };
  text.split(/\r?\n/).forEach((rawLine, index) => {
    const delimiter = delimiters[nextDelimiter];
    if (delimiter) {
      if ((delimiter.stripTabs ? rawLine.replace(/^\t+/, '') : rawLine) === delimiter.name) nextDelimiter++;
      else instructions.at(-1)?.heredocLines?.push({ line: index + 1, text: rawLine.trim() });
      return;
    }
    const trimmed = rawLine.trim();
    if (readingDirectives) {
      const directive = /^#\s*(syntax|escape|check)\s*=\s*(\S.*)$/i.exec(trimmed);
      readingDirectives = Boolean(directive);
      if (directive?.[1].toLowerCase() === 'escape' && ['\\', '`'].includes(directive[2])) {
        escape = directive[2];
      }
    }
    // Docker skips empty and comment lines, also inside a continuation.
    if (trimmed.startsWith('#') || !trimmed) return;
    const continued = trimmed.endsWith(escape) && trimmed.at(-2) !== escape;
    const content = continued ? trimmed.slice(0, -1) : trimmed;
    if (pending) pending.text += ' ' + content;
    else pending = { line: index + 1, text: content };
    if (!continued) finishPending();
  });
  // A continuation on the last line still ends the instruction.
  finishPending();
  return instructions;
}

function parseStages(instructions: readonly DockerInstruction[]) {
  const stages: DockerStage[] = [];
  for (const instruction of instructions) {
    if (instruction.name === 'FROM') {
      const tokens = instruction.args.split(/\s+/).filter((token) => !token.startsWith('--'));
      const aliasIndex = tokens.findIndex((token) => token.toLowerCase() === 'as');
      stages.push({
        image: tokens[0] ?? '',
        alias: aliasIndex === -1 ? undefined : tokens[aliasIndex + 1]?.toLowerCase(),
        line: instruction.line,
        instructions: [],
      });
    } else stages.at(-1)?.instructions.push(instruction);
  }
  return stages;
}

function isStageName(image: string, stages: readonly DockerStage[]) {
  return stages.some((stage) => stage.alias === image.toLowerCase());
}

function unpinnedFinding(stage: DockerStage, earlierStages: readonly DockerStage[]): FileFinding | undefined {
  const image = stage.image;
  if (!image || image === 'scratch' || image.includes('$') || image.includes('@')) return undefined;
  if (isStageName(image, earlierStages)) return undefined;
  const tag = baseNameOf(image).split(':')[1];
  if (tag && tag !== 'latest') return undefined;
  const problem = tag ? 'uses the :latest tag' : 'has no tag';
  return {
    ruleId: 'dockerfile-unpinned-base-image',
    line: stage.line,
    message: `Base image "${image}" ${problem}. Pin a version tag, or a digest for reproducible builds.`,
  };
}

// The last USER wins; a stage without one inherits from its base stage.
function effectiveUser(
  stage: DockerStage,
  stages: readonly DockerStage[],
  visited = new Set<DockerStage>(),
): DockerInstruction | undefined {
  const users = stage.instructions.filter((instruction) => instruction.name === 'USER');
  if (users.length) return users.at(-1);
  const base = stages.find((candidate) => candidate.alias === stage.image.toLowerCase());
  if (!base || visited.has(base)) return undefined;
  return effectiveUser(base, stages, visited.add(stage));
}

// The registry image a stage ultimately builds on, following FROM <earlier stage> links.
function registryImage(stage: DockerStage, stages: readonly DockerStage[], visited = new Set<DockerStage>()): string {
  const base = stages.find((candidate) => candidate.alias === stage.image.toLowerCase());
  if (!base || visited.has(base)) return stage.image;
  return registryImage(base, stages, visited.add(stage));
}

// Every stage the dynamic name can select ends as a non-root user.
function dynamicBaseRunsAsNonRoot(
  final: DockerStage,
  stages: readonly DockerStage[],
  instructions: readonly DockerInstruction[],
): boolean {
  const defaults = argumentDefaults(instructions, final.line);
  const candidates = candidateBaseStages(final.image, stages.slice(0, -1), defaults);
  return (
    candidates.length > 0 &&
    candidates.every((candidate) => {
      const name = effectiveUser(candidate, stages)?.args.trim().split(':')[0];
      return name !== undefined && !name.includes('$') && !/^(?:root|0)$/i.test(name);
    })
  );
}

function inheritedRootReason(image: string): string | undefined {
  const imageName = baseNameOf(image).split(':')[0];
  if (privilegeDroppingImage.test(imageName)) return privilegeDroppingReason;
  return gitpodWorkspaceImage.test(image) ? gitpodReason : undefined;
}

function rootFinding(
  stages: readonly DockerStage[],
  instructions: readonly DockerInstruction[],
): FileFinding | undefined {
  const final = stages[stages.length - 1];
  const user = effectiveUser(final, stages);
  if (!user) {
    const image = registryImage(final, stages);
    if (image === 'scratch' || nonRootImage.test(image)) return undefined;
    if (dynamicBaseRunsAsNonRoot(final, stages, instructions)) return undefined;
    const contextualReason = inheritedRootReason(image);
    return {
      ruleId: 'dockerfile-runs-as-root',
      line: final.line,
      ...(contextualReason && { contextualReason }),
      message:
        'The final stage inherits its user from the base image. Verify the inherited user is non-root or set USER explicitly.',
    };
  }
  const name = user.args.trim().split(':')[0];
  if (name.includes('$') || !/^(?:root|0)$/i.test(name)) return undefined;
  const dropsPrivileges =
    final.instructions.some(({ name: instructionName }) => instructionName === 'ENTRYPOINT') &&
    final.instructions.some(
      ({ name: instructionName, args }) => instructionName === 'RUN' && privilegeDropTool.test(args),
    );
  return {
    ruleId: 'dockerfile-runs-as-root',
    line: user.line,
    ...(dropsPrivileges && { contextualReason: privilegeDropReason }),
    message: 'The final USER is root, so the container runs as root. Switch to a non-root account.',
  };
}

function assignments(args: string) {
  return [...args.matchAll(keyValuePair)].map(([, key, value]): [string, string] => [
    key,
    value.replace(/^(["'])(.*)\1$/, '$2'),
  ]);
}

// ENV also accepts the legacy `ENV KEY value` form.
function envAssignments(args: string): [string, string][] {
  if (/^[A-Za-z_][\w.]*=/.test(args)) return assignments(args);
  const [key, ...rest] = args.split(/\s+/);
  return key && rest.length ? [[key, rest.join(' ')]] : [];
}

function copySources(args: string) {
  if (/(?:^|\s)--from=/.test(args)) return [];
  const operands = args.replace(/^(?:--\S+\s+)*/, '');
  if (operands.startsWith('[')) {
    try {
      const paths: unknown = JSON.parse(operands);
      return Array.isArray(paths) && paths.every((path) => typeof path === 'string') ? paths.slice(0, -1) : [];
    } catch {
      return [];
    }
  }
  const words = operands.split(/\s+/);
  return words.filter((word) => word && !word.startsWith('--')).slice(0, -1);
}

const debugSentinel = /^(?:deadbeef|cafebabe|feedface|baadf00d)$/i;

function secretBuildFindings({ name, args, line }: DockerInstruction, isolatedBuildStage: boolean): FileFinding[] {
  if (name === 'ARG' || name === 'ENV') {
    const pairs = name === 'ARG' ? assignments(args) : envAssignments(args);
    return pairs
      .filter(([key, value]) => isSecretKey(key) && !isPlaceholderValue(value, key))
      .map(([key, value]) => ({
        ruleId: 'dockerfile-secret-in-build',
        line,
        ...(isolatedBuildStage &&
          name === 'ARG' &&
          debugSentinel.test(value) && {
            contextualReason:
              'This build-stage argument resembles a debug placeholder. Verify the deployed secret is supplied separately.',
          }),
        message: `${name} "${key}" has a secret default baked into the image layers. Pass it at run time or as a build secret mount.`,
      }));
  }
  if (name !== 'COPY' && name !== 'ADD') return [];
  return copySources(args)
    .map(baseNameOf)
    .filter((baseName) => secretFile.test(baseName) && !templateEnvFile.test(baseName) && !isPublicPemFile(baseName))
    .map((baseName) => ({
      ruleId: 'dockerfile-secret-in-build',
      line,
      message: `${name} puts "${baseName}" into the image. Mount it as a build secret or provide it at run time.`,
    }));
}

function remoteAddFindings({ name, args, line }: DockerInstruction): FileFinding[] {
  if (name !== 'ADD' || /(?:^|\s)--checksum=/.test(args)) return [];
  if (!copySources(args).some((word) => /^https?:\/\//i.test(word))) return [];
  return [
    {
      ruleId: 'dockerfile-add-remote-url',
      line,
      message:
        'ADD fetches a remote URL without verification. Download with curl and check a checksum, or COPY a local file.',
    },
  ];
}

// A COPY or bind mount that names the npm lockfile.
const lockfileSource = /(?:^|[\s/"=,[])(?:package-lock\.json|npm-shrinkwrap\.json)(?=[\s",\]]|$)/;
// The usual `package*.json` glob, which copies package-lock.json only when one exists (it never
// matches npm-shrinkwrap.json).
const lockfileGlob = /(?:^|[\s/"=,[])package\*(?:\.json)?(?=[\s",\]]|$)/;
// The npm install pattern runs on one simple command at a time (see `simpleCommands`), in which
// quoted text has become the placeholder word `_`, so it needs no separators or quotes.
// `NAME=value` before the command (`FOO="a b" npm install` reads as `FOO=_ npm install`).
const assignment = String.raw`[A-Za-z_]\w*=\S*\s+`;
// npm options before the subcommand, each with an optional value (`npm --prefix /app install`).
const globalOption = String.raw`\s+-\S+(?:\s+(?!(?:install|i)(?:\s|$))[^\s-]\S*)?`;
// Options after the subcommand whose value is a separate word (`--registry https://...`), which
// would otherwise look like a package name.
const valueOption = String.raw`\s+--(?:registry|omit|include|cache|prefix|userconfig|loglevel|install-strategy|workspace|tag|before)\s+[^\s-]\S*`;
// An output or input redirection (`> /dev/null`, `2>&1`, `&> log`).
const redirection = String.raw`\s+(?:&|\d*)[<>]{1,2}&?\s*[^\s<>]\S*`;
// `npm install` or `npm i` as the whole command, also after a shell keyword, a `!` negation or
// assignments, with only options and redirections after it: installing named packages
// (`npm install -g pnpm`) is a different operation that `npm ci` cannot replace. The group holds
// the npm command without the assignments before it.
const bareNpmInstall = new RegExp(
  String.raw`^\s*(?:(?:if|elif|while|until|then|do|else)\s+)?(?:!\s+)?(?:${assignment})*(npm(?:${globalOption})*\s+(?:install|i)(?:${valueOption}|${redirection}|\s+-\S+)*)\s*$`,
);
// Without a lockfile `npm ci` has nothing to install from, and a lockfile-only update installs
// nothing. The options may come before or after the subcommand, but not in an assignment value.
const ciCannotReplace = /(?:^|\s)(?:--no-package-lock|--package-lock=false|--package-lock-only)(?=\s|$)/;
// A shell and its script flag, possibly combined with others (`-c`, `-lc`, `-ec`).
const shellName = /^(?:\/(?:usr\/)?bin\/)?(?:ba|da|a|z)?sh$/;
const shellScriptFlag = /^-[A-Za-z]*c$/;
// A command whose next quoted word is a script that shell runs: `sh -c "..."`, `bash -lc '...'`.
const shellScriptCommand =
  /^\s*(?:(?:if|elif|while|until|then|do|else)\s+)?(?:[\w./-]*\/)?(?:ba|da|a|z)?sh\s+-[A-Za-z]*c\s*$/;
// Only a short command head is checked for `sh -c`, so a long command with many quoted words stays linear.
const commandHeadLimit = 64;
// `else npm install` after `[ -f package-lock.json ]`: the install only runs without a lockfile.
const lockfileTest = /(?:\[\[?|\btest)\s+-[ef]\s+(?:\S*\/)?package-lock\.json\b/;
const lockfileFallbackReason =
  'The install runs only in the else branch of a package-lock.json test, as a fallback when the lockfile is missing.';

// A RUN whose only argument is a heredoc runs the heredoc body with the default shell.
const shellHeredocOnly = /^\d*<<-?\S+$/;
// A quoted string runs to the end of the text when it is never closed, so the pattern cannot
// fail on a stray quote and retry at every later position.
const quotedString = String.raw`'[^']*(?:'|$)|"(?:[^"\\]|\\(?:[\s\S]|$))*(?:"|$)`;
// Quoted strings and single characters, so a `#` inside quotes is not read as a comment.
const quotedOrCharacter = new RegExp(String.raw`${quotedString}|[\s\S]`, 'g');
// Quoted strings, command separators and single characters.
const shellPiece = new RegExp(String.raw`${quotedString}|[;&|()\n]|[\s\S]`, 'g');
const commandSeparator = /^[;&|()\n]$/;

// The command up to a `#` that starts a word outside quotes.
function withoutShellComment(command: string): string {
  let previous = '';
  for (const { 0: part, index } of command.matchAll(quotedOrCharacter)) {
    if (part === '#' && (!previous || /\s/.test(previous))) return command.slice(0, index).trimEnd();
    previous = part.at(-1) ?? '';
  }
  return command;
}

// The text of a quoted word without its quotes and escapes.
function unquoted(word: string): string {
  const closed = word.length > 1 && word.endsWith(word[0]);
  const body = word.slice(1, closed ? -1 : undefined);
  return word.startsWith('"') ? body.replaceAll(/\\([\s\S])/g, '$1') : body;
}

// The simple commands of a shell line, split at unquoted `;`, `&`, `|`, `(`, `)` and newlines.
// Quoted text becomes the placeholder word `_`, so `echo "cd app && npm install"` stays one echo,
// except the script of `sh -c "..."`, which that shell runs and is split the same way.
function simpleCommands(line: string, nested = false): string[] {
  const commands: string[] = [];
  let current = '';
  for (const { 0: piece, index } of line.matchAll(shellPiece)) {
    // `2>&1` and `&> file` are redirections, not a background `&`.
    const inRedirection = piece === '&' && (/[<>]/.test(current.at(-1) ?? '') || line[index + 1] === '>');
    if (commandSeparator.test(piece) && !inRedirection) {
      commands.push(current);
      current = '';
    } else if (!/^['"]/.test(piece)) {
      current += piece;
    } else if (!nested && current.length <= commandHeadLimit && shellScriptCommand.test(current)) {
      commands.push(...simpleCommands(unquoted(piece), true));
      current = '';
    } else {
      current += '_';
    }
  }
  commands.push(current);
  return commands;
}

// Whether an install on this line is one `npm ci` could replace: `normal`, `fallback` when it only
// runs after a failed lockfile test, or undefined.
function npmInstallKind(line: string): 'normal' | 'fallback' | undefined {
  let kind: 'fallback' | undefined;
  for (const command of simpleCommands(line)) {
    const npmCommand = bareNpmInstall.exec(command)?.[1];
    if (npmCommand === undefined || ciCannotReplace.test(npmCommand)) continue;
    if (!/^\s*else\s/.test(command) || !lockfileTest.test(line)) return 'normal';
    kind = 'fallback';
  }
  return kind;
}

// The RUN command without its flags or a trailing shell comment, with an exec-form array
// (`["npm", "install"]`) joined into words.
function runCommand(args: string): string {
  const command = args.replace(/^(?:--\S+\s+)*/, '');
  if (!command.startsWith('[')) return withoutShellComment(command);
  try {
    const words: unknown = JSON.parse(command);
    if (!Array.isArray(words) || !words.every((word) => typeof word === 'string')) return command;
    // A shell's `-c` script, with any later words as its positional arguments.
    return words.length >= 3 && shellName.test(words[0]) && shellScriptFlag.test(words[1]) ? words[2] : words.join(' ');
  } catch {
    return command;
  }
}

// The shell commands a RUN executes, each with the line it is on.
function runCommands({ args, line, heredocLines }: DockerInstruction): { line: number; command: string }[] {
  const command = runCommand(args);
  if (!heredocLines || !shellHeredocOnly.test(command)) return [{ line, command }];
  // A body line ending in a backslash continues on the next one, as in the shell.
  const commands: { line: number; command: string }[] = [];
  let pending: { line: number; command: string } | undefined;
  for (const body of heredocLines) {
    const continued = body.text.endsWith('\\');
    const part = continued ? body.text.slice(0, -1) : body.text;
    pending = pending
      ? { line: pending.line, command: `${pending.command} ${part}` }
      : { line: body.line, command: part };
    if (continued) continue;
    commands.push({ line: pending.line, command: withoutShellComment(pending.command) });
    pending = undefined;
  }
  if (pending) commands.push({ line: pending.line, command: withoutShellComment(pending.command) });
  return commands;
}

// `inherited` is true when the stage builds FROM an earlier stage that already has the lockfile.
function npmInstallFindings(
  stage: DockerStage,
  lockfileBeside: boolean,
  inherited: boolean,
): { findings: FileFinding[]; hasLockfile: boolean } {
  const copiesLockfile = (args: string) => lockfileSource.test(args) || (lockfileBeside && lockfileGlob.test(args));
  let lockfileCopied = inherited;
  const findings: FileFinding[] = [];
  for (const instruction of stage.instructions) {
    const { name, args } = instruction;
    if ((name === 'COPY' || name === 'ADD') && copiesLockfile(args)) lockfileCopied = true;
    if (name !== 'RUN' || (!lockfileCopied && !copiesLockfile(args))) continue;
    for (const { line, command } of runCommands(instruction)) {
      // One finding per command line when any install on it is one `npm ci` could replace.
      const kind = npmInstallKind(command);
      if (!kind) continue;
      findings.push({
        ruleId: 'dockerfile-npm-install',
        line,
        message:
          'RUN uses `npm install` although the stage has the lockfile. When package.json and the lockfile disagree, npm install resolves other versions and rewrites the lockfile instead of failing, and it is slower than `npm ci`. Use `npm ci`.',
        ...(kind === 'fallback' && { contextualReason: lockfileFallbackReason }),
      });
    }
  }
  return { findings, hasLockfile: lockfileCopied };
}

// Only package-lock.json counts, because the `package*.json` glob does not copy npm-shrinkwrap.json.
function hasLockfileBeside(file: string): boolean {
  return existsSync(join(dirname(file), 'package-lock.json'));
}

// Comments, blank lines and parser directives are already skipped, so this is the first instruction.
function startsAsDockerfile(instructions: readonly DockerInstruction[]) {
  const [first] = instructions;
  if (first?.name === 'ARG') return true;
  return first?.name === 'FROM' && !pythonImport.test(first.args);
}

function checkDockerfile(file: string, text: string, lockfileBeside = hasLockfileBeside(file)): FileFinding[] {
  const instructions = logicalInstructions(text);
  if (languageExtension.test(baseNameOf(file)) && !startsAsDockerfile(instructions)) return [];
  const stages = parseStages(instructions);
  if (!stages.length) return [];
  const findings: (FileFinding | undefined)[] = [rootFinding(stages, instructions)];
  stages.forEach((stage, index) => findings.push(unpinnedFinding(stage, stages.slice(0, index))));
  const stagesWithLockfile = new Set<string>();
  for (const stage of stages) {
    const inherited = stagesWithLockfile.has(stage.image.toLowerCase());
    const install = npmInstallFindings(stage, lockfileBeside, inherited);
    findings.push(...install.findings);
    if (install.hasLockfile && stage.alias) stagesWithLockfile.add(stage.alias);
  }
  const baseImages = new Set(stages.map((stage) => stage.image.toLowerCase()));
  const dynamicBase = stages.some((stage) => stage.image.includes('$'));
  const isolatedArguments = new Set<DockerInstruction>();
  for (const stage of stages.slice(0, -1)) {
    if (dynamicBase || !stage.alias || baseImages.has(stage.alias)) continue;
    for (const instruction of stage.instructions) if (instruction.name === 'ARG') isolatedArguments.add(instruction);
  }
  for (const instruction of instructions) {
    findings.push(
      ...secretBuildFindings(instruction, isolatedArguments.has(instruction)),
      ...remoteAddFindings(instruction),
    );
  }
  const isDevelopmentFile = developmentName.test(baseNameOf(file)) || isInDevelopmentFolder(file);
  const contextualReason = isDevelopmentFile ? developmentReason : undefined;
  return findings
    .filter((finding): finding is FileFinding => finding !== undefined)
    .map((finding) => ({ column: 1, ...finding, ...(contextualReason && { contextualReason }) }));
}

// Reuse only a numeric identity explicitly selected in this stage, without changing subsequent build steps.
function previousNumericUser(text: string, rootLine: number): string | undefined {
  const final = parseStages(logicalInstructions(text)).at(-1);
  if (!final) return;
  const index = final.instructions.findIndex(
    (instruction) => instruction.line === rootLine && instruction.name === 'USER',
  );
  if (
    index < 0 ||
    final.instructions
      .slice(index + 1)
      .some(({ name }) => !['CMD', 'ENTRYPOINT', 'LABEL', 'EXPOSE', 'HEALTHCHECK', 'STOPSIGNAL'].includes(name))
  )
    return;
  const user = final.instructions.slice(0, index).findLast(({ name }) => name === 'USER')?.args;
  if (!user || !/^[1-9]\d*(?::(?:0|[1-9]\d*))?$/.test(user)) return;
  const maxId = 2 ** 32 - 2;
  return user.split(':').every((id) => Number(id) <= maxId) ? user : undefined;
}

export { checkDockerfile, hasLockfileBeside, isDockerfile, previousNumericUser };
