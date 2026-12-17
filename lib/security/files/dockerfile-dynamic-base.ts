// The earlier stages a `FROM` with build-argument expansion (`FROM release-${SCOPE}`) can select.
const argumentReference = /\$\{([A-Za-z_]\w*)(?::?[-+][^}]*)?\}|\$([A-Za-z_]\w*)/g;
const keyValuePair = /(?<![\w.])([A-Za-z_]\w*)=("[^"]*"|'[^']*'|\S*)/g;

interface ArgumentInstruction {
  line: number;
  name: string;
  args: string;
}

// The default of each ARG declared before `line`; a later declaration replaces an earlier one.
function argumentDefaults(instructions: readonly ArgumentInstruction[], line: number): Map<string, string> {
  const defaults = new Map<string, string>();
  for (const instruction of instructions) {
    if (instruction.line >= line || instruction.name !== 'ARG') continue;
    for (const [, key, value] of instruction.args.matchAll(keyValuePair))
      defaults.set(key, value.replace(/^(["'])(.*)\1$/, '$2'));
  }
  return defaults;
}

const escapeRegExp = (text: string) => text.replaceAll(/[.*+?^${}()|[\]\\]/g, String.raw`\$&`);

// Arguments with a default are replaced by it; each remaining one matches any text. A name made only
// of unresolved arguments says nothing about which stage it selects, so it matches none.
function candidateBaseStages<Stage extends { alias: string | undefined }>(
  image: string,
  stages: readonly Stage[],
  defaults: ReadonlyMap<string, string>,
): Stage[] {
  if (!image.includes('$')) return [];
  const parts: string[] = [];
  let lastIndex = 0;
  let literal = '';
  for (const reference of image.matchAll(argumentReference)) {
    const before = image.slice(lastIndex, reference.index);
    const resolved = defaults.get(reference[1] ?? reference[2]);
    literal += before + (resolved ?? '');
    parts.push(escapeRegExp(before), resolved === undefined ? '.+' : escapeRegExp(resolved));
    lastIndex = reference.index + reference[0].length;
  }
  const rest = image.slice(lastIndex);
  literal += rest;
  parts.push(escapeRegExp(rest));
  if (!literal) return [];
  const matcher = new RegExp(`^${parts.join('')}$`, 'i');
  return stages.filter((candidate) => candidate.alias !== undefined && matcher.test(candidate.alias));
}

export { argumentDefaults, candidateBaseStages };
