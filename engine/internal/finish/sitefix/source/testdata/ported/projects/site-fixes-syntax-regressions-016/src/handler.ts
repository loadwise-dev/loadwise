async function run() {
  return [await first(), await (log(), second())];
}