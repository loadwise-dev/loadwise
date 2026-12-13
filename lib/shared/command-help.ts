// Reads a command's help text by running its own `--help` path in this process, so completion and option
// suggestions see exactly what `loadwise <command> --help` prints without starting a child CLI for each command.

const longOptionPattern = /--[a-z][a-z0-9-]*/g;

function chunkText(chunk: string | Uint8Array): string {
  return typeof chunk === 'string' ? chunk : Buffer.from(chunk).toString('utf8');
}

/**
 * What `run` prints to standard output when it returns 0, or '' when it fails. Nothing reaches the terminal, and the
 * process exit code is left as it was. Runs must not overlap, since they share the process streams.
 */
async function captureCommandOutput(run: () => Promise<number> | number): Promise<string> {
  const { stdout, stderr } = process;
  const writeOutput = stdout.write;
  const writeError = stderr.write;
  const exitCode = process.exitCode;
  const printed: string[] = [];
  stdout.write = (chunk: string | Uint8Array): boolean => {
    printed.push(chunkText(chunk));
    return true;
  };
  stderr.write = (): boolean => true;
  try {
    return (await run()) === 0 ? printed.join('') : '';
  } catch {
    // A command whose help fails gives no text, as a failed `--help` child process did.
    return '';
  } finally {
    stdout.write = writeOutput;
    stderr.write = writeError;
    process.exitCode = exitCode;
  }
}

/** The long option names, without dashes, that a help text mentions. */
function helpOptionNames(help: string): string[] {
  return [...new Set(help.match(longOptionPattern) ?? [])].map((option) => option.slice(2));
}

export { captureCommandOutput, helpOptionNames };
