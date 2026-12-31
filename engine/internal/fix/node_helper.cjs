'use strict';
// The start of every Node helper of the engine, which runs this text followed by the helper's own. One JSON request per
// line on stdin, one answer per line on stdout, until stdin ends.
const { createInterface } = require('node:readline');

// What the project's code prints must not end up among the answers.
const answer = process.stdout.write.bind(process.stdout);
process.stdout.write = process.stderr.write.bind(process.stderr);

// A global, so each helper that follows can call it.
globalThis.serve = async (operations) => {
  for await (const line of createInterface({ input: process.stdin, crlfDelay: Infinity })) {
    const request = JSON.parse(line);
    let reply;
    try {
      reply = { result: (await operations[request.operation](request)) ?? null };
    } catch (error) {
      reply = { error: String(error?.message ?? error) };
    }
    answer(`${JSON.stringify(reply)}\n`);
  }
};
