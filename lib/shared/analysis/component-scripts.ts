// The `<script>` blocks of Vue and Svelte single-file components, as TypeScript sources the source rules can read.
// Each component becomes one virtual script beside it whose text is the component's with everything outside its
// script blocks blanked to spaces, line breaks kept. Every offset, line and column in the virtual script is therefore
// the same in the component, so findings move back by changing only their file name.
import fs from 'node:fs';
import { createRequire } from 'node:module';
import path from 'node:path';
import type { templateDocument as TemplateDocument } from '../../accessibility/template-elements.js';
import type { MarkupAttribute } from '../../accessibility/markup.js';
import { readComponentSource } from '../system/component-source.js';
import { recordSkippedFile } from '../reporting/coverage-notes.js';
import { relativeToWorkingDirectory } from '../system/posix-path.js';
import { terminalSafe } from '../system/terminal-safe.js';
import type { Finding, SkippedFile } from '../types.js';

const componentFile = /\.(?:vue|svelte)$/i;
const loadModule = createRequire(import.meta.url);
// The template parser loads the compiler, which the changed-lines fast path must not load, so it loads on first use.
let parseTemplate: typeof TemplateDocument | undefined;
// The packages whose projects write Vue or Svelte components.
const componentFrameworks = ['vue', 'nuxt', 'svelte', '@sveltejs/kit'];
const dependencyFields = ['dependencies', 'devDependencies', 'peerDependencies', 'optionalDependencies'];
// A manifest is a small regular file; a larger one, or a link to a device, decides nothing.
const maxManifestBytes = 1 << 20;
const scriptSuffix = '.loadwise-script';
// The suffix names no file a project imports, so module resolution never reaches a virtual script.
const virtualScript = /\.(?:vue|svelte)\.loadwise-script\.tsx?$/i;
// TypeScript parses plain JavaScript too, and a `.ts` script needs no `allowJs` in the project's options.
const jsxLanguages = new Set(['jsx', 'tsx']);
const scriptLanguages = new Set(['', 'js', 'javascript', 'ts', 'typescript', 'jsx', 'tsx']);
const scriptTypes = new Set(['', 'module', 'text/javascript', 'application/javascript', 'text/typescript']);
const blankable = /[^\r\n\u2028\u2029]/g;
// Appended after the component text, so no offset moves: each script is a module, as Vue and Svelte compile it,
// and its top-level names stay out of the global scope the other components' scripts see.
const moduleMarker = '\nexport {};\n';

interface ExtractedScript {
  /** The component text with everything outside its script blocks blanked, then an empty export. */
  text: string;
  extension: '.ts' | '.tsx';
}

function isComponentFile(filename: string): boolean {
  return componentFile.test(filename);
}

/** The component a virtual script was extracted from, or undefined for any other file. */
function componentOfScript(filename: string): string | undefined {
  if (!virtualScript.test(filename)) return undefined;
  return filename.slice(0, filename.lastIndexOf(scriptSuffix));
}

function staticAttribute(attributes: readonly MarkupAttribute[], name: string): string | undefined {
  const attribute = attributes.find((candidate) => candidate.name === name);
  if (!attribute) return undefined;
  return attribute.value.kind === 'static' ? attribute.value.text.trim().toLowerCase() : '\0dynamic';
}

// An external `src` script or another language (`lang="coffee"`, a `text/x-template`) is not this component's code.
function scriptLanguage(attributes: readonly MarkupAttribute[]): string | undefined {
  if (attributes.some(({ name }) => name === 'src')) return undefined;
  const language = staticAttribute(attributes, 'lang') ?? '';
  const type = staticAttribute(attributes, 'type') ?? '';
  return scriptLanguages.has(language) && scriptTypes.has(type) ? language : undefined;
}

// The parser reports each top-level script body as text; its offset is where that exact text sits between the
// opening tag's `>` and the closing `</script`.
function bodyOffset(text: string, body: string, from: number): number | undefined {
  for (let offset = text.indexOf(body, from); offset !== -1; offset = text.indexOf(body, offset + 1)) {
    const end = offset + body.length;
    if (text[offset - 1] === '>' && text.slice(end, end + 8).toLowerCase() === '</script') return offset;
  }
  return undefined;
}

interface ScriptBlock {
  start: number;
  end: number;
  language: string;
}

function templateParser(): typeof TemplateDocument {
  const templateElements: { templateDocument: typeof TemplateDocument } = loadModule(
    '../../accessibility/template-elements.js',
  );
  return templateElements.templateDocument;
}

/** The script blocks of a component, in order. Throws when a block cannot be located. */
function scriptBlocks(filename: string, text: string): ScriptBlock[] {
  const bodies: { body: string; language: string }[] = [];
  const dialect = filename.toLowerCase().endsWith('.svelte') ? 'svelte' : 'vue';
  parseTemplate ??= templateParser();
  parseTemplate(filename, text, dialect, {
    observers: {
      script(body, attributes) {
        const language = scriptLanguage(attributes);
        if (language !== undefined) bodies.push({ body, language });
      },
    },
  });
  const blocks: ScriptBlock[] = [];
  let cursor = 0;
  for (const { body, language } of bodies) {
    const start = bodyOffset(text, body, cursor);
    if (start === undefined) throw new Error('Could not locate a <script> block.');
    cursor = start + body.length;
    blocks.push({ start, end: cursor, language });
  }
  return blocks;
}

/**
 * The scripts of one component, or undefined when it has none to analyze. Throws when the blocks cannot be located,
 * so the caller can skip the component.
 */
function extractComponentScript(filename: string, text: string): ExtractedScript | undefined {
  const blocks = scriptBlocks(filename, text);
  if (!blocks.some(({ start, end }) => text.slice(start, end).trim())) return undefined;
  let blanked = '';
  let cursor = 0;
  for (const { start, end } of blocks) {
    blanked += text.slice(cursor, start).replaceAll(blankable, ' ') + text.slice(start, end);
    cursor = end;
  }
  blanked += text.slice(cursor).replaceAll(blankable, ' ') + moduleMarker;
  const extension = blocks.some(({ language }) => jsxLanguages.has(language)) ? '.tsx' : '.ts';
  return { text: blanked, extension };
}

/** True when `offset` of a component's text lies in one of its script blocks, where the source rules report. */
function isInComponentScript(filename: string, text: string, offset: number): boolean {
  if (!isComponentFile(filename)) return false;
  try {
    return scriptBlocks(filename, text).some(({ start, end }) => offset >= start && offset <= end);
  } catch {
    // A component whose blocks cannot be located had no script analyzed.
    return false;
  }
}

/**
 * Whether a `package.json` in `directory` or a folder above it depends on Vue, Nuxt or Svelte. The native engine lists
 * components with a second config parse, which projects without these frameworks skip.
 */
function usesComponentFramework(directory: string, seen = new Map<string, boolean>()): boolean {
  const known = seen.get(directory);
  if (known !== undefined) return known;
  let manifest: Record<string, unknown> | undefined;
  try {
    const manifestFile = path.join(directory, 'package.json');
    const stat = fs.statSync(manifestFile);
    if (stat.isFile() && stat.size <= maxManifestBytes) manifest = JSON.parse(fs.readFileSync(manifestFile, 'utf8'));
  } catch {
    // A folder without a readable manifest decides nothing; its parent may.
  }
  const declares = dependencyFields.some((field) => {
    const dependencies = manifest?.[field];
    return (
      typeof dependencies === 'object' &&
      dependencies !== null &&
      componentFrameworks.some((name) => name in dependencies)
    );
  });
  const parent = path.dirname(directory);
  const result = declares || (parent !== directory && usesComponentFramework(parent, seen));
  seen.set(directory, result);
  return result;
}

/** Records a component whose scripts the scan skipped; `reason` may start with the component's own location. */
function recordSkippedComponent(skippedFiles: SkippedFile[] | undefined, component: string, reason: string): void {
  const file = relativeToWorkingDirectory(component);
  const located = reason.startsWith(file) ? reason : `${file}: ${reason}`;
  if (skippedFiles)
    recordSkippedFile(
      skippedFiles,
      { file, reason: located },
      terminalSafe(`${located} Skipped the script blocks of that component.`),
    );
}

/**
 * The virtual scripts of one scan. `select` swaps each component a config reports for its virtual script, once per
 * scan; `read` answers the compiler for a virtual path.
 */
class ComponentScripts {
  private readonly scripts = new Map<string, string>();
  private readonly analyzed = new Set<string>();

  constructor(
    private readonly skippedFiles: SkippedFile[],
    private readonly canonical: (filename: string) => string,
  ) {}

  /**
   * A config's roots with its reported components replaced by their virtual scripts, and the inputs to report: every
   * virtual script, and each other source `analyzes` accepts. A component the scan does not report adds no types,
   * since no import resolves to it.
   */
  select(
    configRoots: readonly string[],
    analyzes: (filename: string) => boolean,
    isSourceInput: (filename: string) => boolean,
  ): { roots: string[]; inputs: string[] } {
    const roots = configRoots.flatMap((filename) => {
      if (!isComponentFile(filename)) return [filename];
      const key = this.canonical(path.resolve(filename));
      if (this.analyzed.has(key) || !analyzes(filename)) return [];
      this.analyzed.add(key);
      const script = this.add(filename);
      return script === undefined ? [] : [script];
    });
    const reports = (filename: string) => componentOfScript(filename) !== undefined || analyzes(filename);
    return { roots, inputs: roots.filter((filename) => isSourceInput(filename) && reports(filename)) };
  }

  private add(component: string): string | undefined {
    const absolute = path.resolve(component);
    let extracted: ExtractedScript | undefined;
    try {
      const text = readComponentSource(absolute, absolute.toLowerCase().endsWith('.svelte') ? 'Svelte' : 'Vue');
      extracted = extractComponentScript(absolute, text);
    } catch (error) {
      recordSkippedComponent(this.skippedFiles, absolute, error instanceof Error ? error.message : String(error));
      return undefined;
    }
    if (!extracted) return undefined;
    const script = absolute + scriptSuffix + extracted.extension;
    this.scripts.set(script, extracted.text);
    return script;
  }

  read(filename: string): string | undefined {
    return virtualScript.test(filename) ? this.scripts.get(path.resolve(filename)) : undefined;
  }

  /** The compiler host's `readFile`, answering virtual paths before the disk. */
  reader(readFile: (filename: string) => string | undefined): (filename: string) => string | undefined {
    return (filename) => this.read(filename) ?? readFile(filename);
  }

  get size(): number {
    return this.scripts.size;
  }
}

/**
 * Moves a finding from a virtual script to its component. The offsets match, but an automatic fix is built for a
 * whole TypeScript file and could edit outside the script block, so component findings carry none.
 */
function toComponentFinding(finding: Finding, scriptFile: string): Finding {
  const component = componentOfScript(finding.file ?? scriptFile);
  if (component === undefined) return finding;
  finding.file = component;
  delete finding.fix;
  if (Array.isArray(finding.trace)) {
    for (const step of finding.trace) step.file = componentOfScript(step.file) ?? step.file;
  }
  return finding;
}

/**
 * The extensions that make a config's `include` list Vue and Svelte components beside its sources. 7 is
 * `ScriptKind.Deferred`, written as a number because the declaration-path reader loads this module without a compiler.
 */
const componentExtensions = [
  { extension: '.vue', isMixedContent: true, scriptKind: 7 },
  { extension: '.svelte', isMixedContent: true, scriptKind: 7 },
] as const;

export {
  ComponentScripts,
  componentExtensions,
  componentOfScript,
  extractComponentScript,
  isComponentFile,
  isInComponentScript,
  recordSkippedComponent,
  toComponentFinding,
  usesComponentFramework,
};
