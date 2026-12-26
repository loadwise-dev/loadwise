// Writes, or with `check` compares, a committed JSON table the Go engine embeds. It is formatted as the repository's
// formatter leaves it, so that generating it and committing it give the same bytes.
import fs from 'node:fs';
import path from 'node:path';
import prettier from 'prettier';

export async function writeGenerated(output, value, { check, command }) {
  const options = await prettier.resolveConfig(output);
  const text = await prettier.format(JSON.stringify(value, null, 1), { ...options, filepath: output });
  const name = path.relative(process.cwd(), output);
  if (!check) {
    fs.mkdirSync(path.dirname(output), { recursive: true });
    fs.writeFileSync(output, text);
    console.log(`Wrote ${name}.`);
    return;
  }
  const committed = fs.existsSync(output) ? fs.readFileSync(output, 'utf8') : '';
  if (committed.replaceAll('\r\n', '\n') === text.replaceAll('\r\n', '\n')) return;
  console.error(`${name} is out of date; run ${command}.`);
  process.exitCode = 1;
}
