// One glob dialect for every loadwise pattern (config ignore and overrides, workspace package lists, entry-point
// paths named by tool configs): `*` matches within a folder, `**` any depth, `?` one character and `{a,b}`
// alternatives. Tool configs such as mocha also expand `[abc]`, `[a-z]` and `[!abc]` classes, so their callers
// opt in; loadwise's own config keeps brackets literal for folder names such as Next.js `[id]`.
import { normalizeSlashes } from './posix-path.js';

const MAX_BRACE_DEPTH = 8;

type GlobOptions = { characterClasses?: boolean };

type CharacterClass = { end: number; source: string };

// A class never matches a slash. Empty, slash-holding or invalid classes such as `[!]` or `[z-a]` stay literal.
function characterClassAt(pattern: string, start: number, options: GlobOptions): CharacterClass | undefined {
  if (!options.characterClasses || pattern[start] !== '[') return;
  const end = pattern.indexOf(']', start + 1);
  if (end <= start + 1) return;
  const body = pattern.slice(start + 1, end);
  const negated = body.startsWith('!') || body.startsWith('^');
  const members = negated ? body.slice(1) : body;
  if (!members || members.includes('/')) return;
  // A leading hyphen stays literal rather than starting a range from the added slash.
  const memberSource = members.replaceAll(/[\\[^]/g, '\\$&').replace(/^-/, String.raw`\-`);
  const classSource = negated ? `[^/${memberSource}]` : `(?!/)[${memberSource}]`;
  try {
    new RegExp(classSource);
  } catch {
    return;
  }
  return { end, source: classSource };
}

// Maps each opening brace that has a closing brace to whether it is a real alternation group. Braces nested
// deeper than MAX_BRACE_DEPTH stay paired but literal, so their commas and closers never alter an outer group.
// Braces inside a character class are class members, not groups.
function pairBraces(pattern: string, options: GlobOptions = {}): Map<number, boolean> {
  const closeOfOpen = new Map<number, number>();
  const openIndexes: number[] = [];
  for (let index = 0; index < pattern.length;) {
    const characterClass = characterClassAt(pattern, index, options);
    if (!characterClass && pattern[index] === '{') openIndexes.push(index);
    else if (pattern[index] === '}' && openIndexes.length) closeOfOpen.set(openIndexes.pop() ?? index, index);
    index = (characterClass?.end ?? index) + 1;
  }
  // Unmatched openings stay literal and must not count toward the nesting depth of real pairs.
  const pairs = new Map<number, boolean>();
  const pairedCloses: number[] = [];
  for (let index = 0; index < pattern.length; index++) {
    if (closeOfOpen.has(index)) {
      pairs.set(index, pairedCloses.length < MAX_BRACE_DEPTH);
      pairedCloses.push(closeOfOpen.get(index) ?? index);
    } else if (pairedCloses.at(-1) === index) pairedCloses.pop();
  }
  return pairs;
}

type CharacterTest = (character: string) => boolean;

// One character, any run of characters from a set, or alternative sequences.
type GlobNode =
  | { kind: 'one'; accepts: CharacterTest }
  | { kind: 'many'; accepts: CharacterTest }
  | { kind: 'either'; options: GlobNode[][] };

// The automaton's states: one that reads a character, or one that moves on without reading. State 0 accepts.
type GlobState = { accepts?: CharacterTest; next: number[] };

const lineTerminators = new Set(['\n', '\r', '\u2028', '\u2029']);
const notSlash: CharacterTest = (character) => character !== '/';
// What a regular expression's `.` reads without the dotAll flag, which the earlier compiled patterns used.
const notLineTerminator: CharacterTest = (character) => !lineTerminators.has(character);
const anything: CharacterTest = () => true;

function literal(expected: string): GlobNode {
  return { kind: 'one', accepts: (character) => character === expected };
}

function characterClassTest(source: string): CharacterTest {
  const expression = new RegExp(`^${source}$`);
  return (character) => expression.test(character);
}

function parseGlob(rawPattern: string, options: GlobOptions = {}): GlobNode[] {
  const pattern = rawPattern.replaceAll(/(?:\*\*\/)+/g, '**/').replaceAll(/\*{3,}/g, '**');
  let sequence: GlobNode[] = [];
  const bracePairs = pairBraces(pattern, options);
  // Literal braces only mark their nesting; a group keeps its finished alternatives and the enclosing sequence.
  const openBraces: ({ group: false } | { group: true; options: GlobNode[][]; enclosing: GlobNode[] })[] = [];
  for (let index = 0; index < pattern.length;) {
    const character = pattern[index];
    const characterClass = characterClassAt(pattern, index, options);
    const innermost = openBraces.at(-1);
    let width = 1;
    if (characterClass) {
      sequence.push({ kind: 'one', accepts: characterClassTest(characterClass.source) });
      width = characterClass.end - index + 1;
    } else if (character === '*' && pattern[index + 1] === '*') {
      const slashFollows = pattern[index + 2] === '/';
      const anyDepth: GlobNode = { kind: 'many', accepts: notLineTerminator };
      sequence.push(slashFollows ? { kind: 'either', options: [[], [anyDepth, literal('/')]] } : anyDepth);
      width = slashFollows ? 3 : 2;
    } else if (character === '*') sequence.push({ kind: 'many', accepts: notSlash });
    else if (character === '?') sequence.push({ kind: 'one', accepts: notSlash });
    else if (character === '{' && bracePairs.has(index)) {
      if (bracePairs.get(index) === true) {
        openBraces.push({ group: true, options: [], enclosing: sequence });
        sequence = [];
      } else {
        openBraces.push({ group: false });
        sequence.push(literal('{'));
      }
    } else if (character === ',' && innermost?.group) {
      innermost.options.push(sequence);
      sequence = [];
    } else if (character === '}' && innermost) {
      openBraces.pop();
      if (innermost.group) {
        innermost.options.push(sequence);
        sequence = innermost.enclosing;
        sequence.push({ kind: 'either', options: innermost.options });
      } else sequence.push(literal('}'));
    } else sequence.push(literal(character));
    index += width;
  }
  return sequence;
}

// Builds the states for `nodes` that continue to state `next`, and returns the first one.
function compileSequence(nodes: readonly GlobNode[], next: number, states: GlobState[]): number {
  let start = next;
  for (let index = nodes.length - 1; index >= 0; index--) {
    const node = nodes[index];
    if (node.kind === 'one') start = states.push({ accepts: node.accepts, next: [start] }) - 1;
    else if (node.kind === 'either') {
      const options = node.options.map((option) => compileSequence(option, start, states));
      start = states.push({ next: options }) - 1;
    } else {
      const loop = states.push({ next: [] }) - 1;
      const body = states.push({ accepts: node.accepts, next: [loop] }) - 1;
      states[loop].next = [body, start];
      start = loop;
    }
  }
  return start;
}

// A set of automaton states reached after some prefix of the path, with its transitions as they are first needed.
type GlobStep = { states: readonly number[]; accepting: boolean; cached: boolean; next: Map<string, GlobStep> };

// Paths share few distinct characters and state sets, so a few hundred cached steps cover a scan. Past any limit,
// new steps and transitions are still computed but no longer cached, which bounds the memory of one pattern.
const MAX_CACHED_STEPS = 512;
const MAX_CACHED_TRANSITIONS = 4096;
// The automaton states that all cached steps hold together, so wide brace groups cannot fill the cache with large sets.
const MAX_CACHED_STATES = 65_536;

// A compiled pattern. Matching follows every position of the pattern at once (a Thompson automaton), so its time is
// linear in the path for any pattern: a regular expression of several `*` backtracks polynomially on a near miss,
// and config ignores, workspace lists and tool configs from a scanned repository all supply patterns. Each set of
// positions and its transitions are cached as they are met (a lazily built DFA), so a repeated match costs about one
// map lookup per character.
class GlobPattern {
  private readonly states: GlobState[] = [{ next: [] }];
  private readonly steps = new Map<string, GlobStep>();
  private readonly initial: GlobStep;
  private cachedTransitions = 0;
  private cachedStates = 0;

  constructor(nodes: readonly GlobNode[]) {
    this.initial = this.step([compileSequence(nodes, 0, this.states)]);
  }

  test(text: string): boolean {
    let current = this.initial;
    // Code units, as a regular expression without the unicode flag reads them.
    for (let index = 0; index < text.length && current.states.length; index++) {
      const character = text[index];
      let following = current.next.get(character);
      if (!following) {
        following = this.advance(current, character);
        // A transition to an uncached step would keep that step alive outside the caps.
        if (following.cached && this.cachedTransitions < MAX_CACHED_TRANSITIONS) {
          current.next.set(character, following);
          this.cachedTransitions++;
        }
      }
      current = following;
    }
    return current.accepting;
  }

  private advance(current: GlobStep, character: string): GlobStep {
    const targets: number[] = [];
    for (const state of current.states) {
      const { accepts, next } = this.states[state];
      if (accepts?.(character)) for (const target of next) targets.push(target);
    }
    return this.step(targets);
  }

  // The step for the reading states and the accepting state reachable from `from` without reading a character.
  private step(from: readonly number[]): GlobStep {
    const reached = new Set<number>();
    const pending = [...from];
    for (let state = pending.pop(); state !== undefined; state = pending.pop()) {
      if (reached.has(state)) continue;
      reached.add(state);
      if (!this.states[state].accepts) for (const target of this.states[state].next) pending.push(target);
    }
    const states = [...reached]
      .filter((state) => state === 0 || this.states[state].accepts)
      .sort((left, right) => left - right);
    const key = states.join(',');
    const cached = this.steps.get(key);
    if (cached) return cached;
    const cache = this.steps.size < MAX_CACHED_STEPS && this.cachedStates + states.length <= MAX_CACHED_STATES;
    const created: GlobStep = { states, accepting: states.includes(0), cached: cache, next: new Map() };
    if (cache) {
      this.steps.set(key, created);
      this.cachedStates += states.length;
    }
    return created;
  }
}

function globExpression(pattern: string, options: GlobOptions = {}): GlobPattern {
  return new GlobPattern(parseGlob(pattern, options));
}

function normalizeGlob(pattern: string) {
  return normalizeSlashes(pattern).replace(/^\.\//, '').replace(/\/$/, '');
}

// The pattern itself or anything below the folder it names.
function globOrDescendant(pattern: string): GlobPattern {
  const below: GlobNode = { kind: 'either', options: [[], [literal('/'), { kind: 'many', accepts: anything }]] };
  return new GlobPattern([...parseGlob(pattern), below]);
}

// A pattern also matches everything below a folder it names, so "generated" and "generated/**"
// agree.
function createGlobMatcher(patterns: readonly string[]) {
  if (!patterns.length) return () => false;
  const expressions = patterns.map((pattern) => globOrDescendant(normalizeGlob(pattern)));
  return function matches(relativeFile: string) {
    for (const expression of expressions) {
      if (expression.test(relativeFile)) return true;
    }
    return false;
  };
}

type IgnorePattern = string | { include: string };

function anchoredSegments(pattern: string): GlobPattern[] {
  const segments: GlobPattern[] = [];
  for (const segment of pattern.split('/')) {
    // Double stars and brace alternatives spanning a slash can consume multiple segments.
    if (segment.includes('**') || pairBraces(segment).size < [...segment.matchAll(/\{/g)].length) break;
    segments.push(globExpression(segment));
  }
  return segments;
}

// Config ignores apply the last matching rule. Prune an excluded directory only when none of the
// later exceptions can reach it. Anchored segments rule out unrelated subtrees.
function createIgnoreMatcher(patterns: readonly IgnorePattern[]): (relativeFile: string, subtree?: boolean) => boolean {
  if (patterns.every((pattern): pattern is string => typeof pattern === 'string')) return createGlobMatcher(patterns);
  const rules = patterns
    .map((pattern) => {
      const include = typeof pattern !== 'string';
      const normalized = normalizeGlob(include ? pattern.include : pattern);
      return {
        pattern: globOrDescendant(normalized),
        includeSegments: include ? anchoredSegments(normalized) : undefined,
      };
    })
    .reverse();
  return (relativeFile, subtree = false) => {
    const segments = subtree && relativeFile ? relativeFile.split('/') : [];
    let reachableException = false;
    for (const { pattern, includeSegments } of rules) {
      if (pattern.test(relativeFile)) return includeSegments === undefined && !reachableException;
      if (
        subtree &&
        includeSegments &&
        segments.every((segment, index) => includeSegments[index]?.test(segment) !== false)
      ) {
        reachableException = true;
      }
    }
    return false;
  };
}

export { createGlobMatcher, createIgnoreMatcher, GlobPattern, globExpression };
export type { IgnorePattern };
