// Files mocha loads, read from package.json scripts and .mocharc.yml, which config-entry-points.cjs
// cannot parse.
const mochaConfigYaml = /^\.mocharc\.ya?ml$/;
const commandBoundary = /&&|\|\||[;|]/;
// Mocha options that take a value; the value is not a spec.
const mochaValueFlags = new Set([
  '--config',
  '--reporter',
  '-R',
  '--reporter-option',
  '-O',
  '--timeout',
  '-t',
  '--ui',
  '-u',
  '--grep',
  '-g',
  '--fgrep',
  '-f',
  '--exclude',
  '--extension',
  '--slow',
  '-s',
  '--jobs',
  '-j',
  '--retries',
  '--package',
  '--watch-files',
  '--watch-ignore',
  '--node-option',
  '--require',
  '-r',
  '--file',
]);
const mochaLoadFlags = new Set(['--require', '-r', '--file']);

// Specs and loaded files that `mocha ...` names in one shell script, such as `mocha --recursive
// "spec/**/*.js"`.
function mochaScriptPaths(script: string): string[] {
  const paths: string[] = [];
  for (const command of script.split(commandBoundary)) {
    const words = command.split(/\s+/).filter(Boolean);
    const mochaIndex = words.findIndex((word) => /(?:^|[\\/])mocha(?:\.cmd)?$/.test(word.replaceAll(/['"]/g, '')));
    if (mochaIndex === -1) continue;
    const rest = words.slice(mochaIndex + 1).map((word) => word.replaceAll(/^['"]|['"]$/g, ''));
    for (let index = 0; index < rest.length; index++) {
      const word = rest[index];
      if (!word.startsWith('-')) {
        paths.push(word);
        continue;
      }
      const [flag, inlineValue] = word.split('=');
      const value = inlineValue ?? (mochaValueFlags.has(flag) ? rest[++index] : undefined);
      if (value && mochaLoadFlags.has(flag)) paths.push(value);
    }
  }
  return paths;
}

// Values of one `key: value` or `key: [a, b]` line, unquoted, without blanks.
function yamlScalarValues(rawValue: string): string[] {
  return rawValue
    .replaceAll(/^\[|\]$/g, '')
    .split(',')
    .map((value) => value.trim())
    .filter(Boolean)
    .map((value) => value.replaceAll(/^['"]|['"]$/g, ''));
}

function yamlPathValue(raw: string): string {
  let quote: string | undefined;
  let cursor = 0;
  while (cursor < raw.length) {
    const index = cursor++;
    const char = raw[index];
    if (quote) {
      const escaped = quote === '"' ? char === '\\' : char === "'" && raw[cursor] === "'";
      if (escaped) cursor++;
      else if (char === quote) quote = undefined;
      continue;
    }
    const previous = raw[index - 1];
    const separated = index === 0 || /\s/.test(previous);
    if (char === '#' && separated) return raw.slice(0, index).trim();
    if ((char === '"' || char === "'") && (separated || previous === '[' || previous === ',')) quote = char;
  }
  return raw.trim();
}

// `spec`, `file` and `require` entries of a .mocharc.yml: a scalar, an inline list or a block list.
function mochaYamlPaths(text: string): string[] {
  const paths: string[] = [];
  let listing = false;
  for (const line of text.split(/\r?\n/)) {
    const option = line.match(/^(spec|file|require):(.*)$/);
    if (option) {
      const value = yamlPathValue(option[2]);
      listing = value === '';
      paths.push(...yamlScalarValues(value));
      continue;
    }
    const item = listing && line.match(/^\s+-(.*)$/);
    if (item) paths.push(yamlPathValue(item[1]).replaceAll(/^['"]|['"]$/g, ''));
    else if (/^\S/.test(line)) listing = false;
  }
  return paths;
}

export { mochaConfigYaml, mochaScriptPaths, mochaYamlPaths };
