// Writes the TypeScript option declarations the tsconfig package embeds as options.json.
// Regenerate after a TypeScript upgrade, from engine/internal/plan/tsconfig:
//   node optiontable.mjs ../../../.. options.json
import fs from 'node:fs';
import path from 'node:path';
import { createRequire } from 'node:module';

const [worktree, out] = process.argv.slice(2);
const ts = createRequire(path.resolve(worktree, 'package.json'))('typescript');

function declaration(option) {
  const result = { name: option.name };
  if (typeof option.type === 'string') result.type = option.type;
  else {
    result.type = 'enum';
    result.values = [...option.type.entries()];
    if (option.deprecatedKeys) result.deprecatedKeys = [...option.deprecatedKeys];
  }
  if (option.isFilePath) result.isFilePath = true;
  if (option.isCommandLineOnly) result.isCommandLineOnly = true;
  if (option.listPreserveFalsyValues) result.listPreserveFalsyValues = true;
  if (option.disallowNullOrUndefined) result.disallowNullOrUndefined = true;
  if (option.allowConfigDirTemplateSubstitution) result.allowConfigDirTemplateSubstitution = true;
  if (option.extraValidation) result.extraValidation = true;
  if (option.element) result.element = declaration(option.element);
  return result;
}

// optionDeclarations and buildOpts both start with commonOptionsWithBuild; the rest of optionDeclarations is
// commandOptionsWithoutBuild, whose names at the root of a config ask for a compilerOptions object.
let commonOptionsWithBuild = 0;
while (ts.optionDeclarations[commonOptionsWithBuild] === ts.buildOpts[commonOptionsWithBuild]) commonOptionsWithBuild++;

const table = {
  typescript: ts.version,
  commonOptionsWithBuild,
  compilerOptions: ts.optionDeclarations.map(declaration),
  watchOptions: ts.optionsForWatch.map(declaration),
  typeAcquisition: ts.typeAcquisitionDeclarations.map(declaration),
  buildOptions: ts.buildOpts.map(declaration),
};
fs.writeFileSync(out, JSON.stringify(table, null, 1) + '\n');
