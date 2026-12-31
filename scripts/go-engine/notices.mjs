// The third-party notices of one engine binary. The module list is read from the binary itself (`go version -m`), and
// every licence text from the module cache, the Go installation or this checkout. A missing text fails the packaging.
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { cloneDirectory, engineRoot, goCommand, localCommandTimeoutMs, repositoryRoot } from './common.mjs';

const compilerModule = 'github.com/loadwise-dev/loadwise/engine/internal/tsgo';
const licenceFile = /^(?:licen[cs]e|copying|notice|patents|attrib)[^/]*$/i;
const requiredLicenceFile = /^(?:licen[cs]e|copying)/i;
const separator = '='.repeat(80);

// Code compiled into the binary that no Go module names: source vendored under engine/third_party and the PostgreSQL
// parser's WebAssembly, whose npm package carries only its own wrapper's licence.
const embeddedComponents = [
  { title: 'Astro compiler (engine/third_party/astrocompiler)', directory: 'third_party/astrocompiler' },
  { title: 'libpg_query and PostgreSQL (embedded WebAssembly)', directory: 'third_party/libpg_query' },
  { title: 'cvss.js (severity tables in engine/internal/depscan)', directory: 'third_party/cvss' },
];

function goOutput(go, args) {
  const result = spawnSync(go, args, { encoding: 'utf8', windowsHide: true, timeout: localCommandTimeoutMs });
  if (result.status !== 0) throw new Error(`go ${args.join(' ')} failed: ${result.stderr || result.error?.message}`);
  return result.stdout;
}

/** The `dep` lines of `go version -m`, without the generated compiler module, which has its own section. */
function linkedModules(buildInfo) {
  return buildInfo
    .split(/\r?\n/)
    .map((line) => line.split('\t'))
    .filter(([, kind, modulePath]) => kind === 'dep' && modulePath !== compilerModule)
    .map(([, , modulePath, version]) => ({ modulePath, version }));
}

/** The folder of a module in the module cache, which spells a capital letter as `!` and the lower case letter. */
function moduleDirectory(cache, { modulePath, version }) {
  const escaped = `${modulePath}@${version}`.replaceAll(/[A-Z]/g, (letter) => '!' + letter.toLowerCase());
  return path.join(cache, ...escaped.split('/'));
}

/** Every licence and notice file under `directory`, sorted. */
function licenceTexts(directory, recursive) {
  if (!fs.existsSync(directory)) return [];
  return fs
    .readdirSync(directory, { recursive, withFileTypes: true })
    .filter((entry) => entry.isFile() && licenceFile.test(entry.name))
    .map((entry) => path.join(entry.parentPath, entry.name))
    .sort();
}

function section(title, files, baseDirectory) {
  if (!files.some((file) => requiredLicenceFile.test(path.basename(file))))
    throw new Error(`Missing licence text for ${title}. It is compiled into the engine, so its licence must ship.`);
  const texts = files.map((file) => {
    const text = fs.readFileSync(file, 'utf8').replaceAll('\r\n', '\n').trim();
    if (!text) throw new Error(`Empty licence file ${file} for ${title}.`);
    const label = baseDirectory ? path.relative(baseDirectory, file).split(path.sep).join('/') : path.basename(file);
    return `--- ${label}\n\n${text}\n`;
  });
  return `${separator}\n${title}\n${separator}\n\n${texts.join('\n')}`;
}

/** The text of THIRD-PARTY-NOTICES.txt for the built engine `binary`. */
function engineNotices(binary) {
  const go = goCommand();
  if (!go) throw new Error('Go is needed to list the modules linked into the engine.');
  const [goroot, cache] = goOutput(go, ['env', 'GOROOT', 'GOMODCACHE']).trim().split(/\r?\n/);
  const buildInfo = goOutput(go, ['version', '-m', binary]);
  const sections = [
    section('Go standard library and runtime', licenceTexts(goroot, false)),
    section('typescript-go', licenceTexts(cloneDirectory, false)),
    ...linkedModules(buildInfo).map((linked) =>
      section(`${linked.modulePath} ${linked.version}`, licenceTexts(moduleDirectory(cache, linked), false)),
    ),
    ...embeddedComponents.map(({ title, directory }) => {
      const root = path.join(engineRoot, directory);
      return section(title, licenceTexts(root, true), root);
    }),
    section('libpg-query (npm package of the WebAssembly)', [
      ...licenceTexts(path.join(repositoryRoot, 'node_modules', 'libpg-query'), false),
    ]),
  ];
  return `Third-party software compiled into the Loadwise scan engine.\n\n${sections.join('\n')}`;
}

export { engineNotices, licenceTexts, linkedModules, moduleDirectory, section };
