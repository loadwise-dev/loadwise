/** JSON parse errors can quote the scanner output, which may include private source text. */
export function parseEngineJson<Result>(output: string, operation: string): Result {
  try {
    return JSON.parse(output);
  } catch {
    throw new Error(`The scanner returned invalid JSON for ${operation}.`);
  }
}
