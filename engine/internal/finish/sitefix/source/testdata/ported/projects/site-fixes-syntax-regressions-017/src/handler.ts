async function run() {
  return { x: await first(), y: await (log(), second()) };
}