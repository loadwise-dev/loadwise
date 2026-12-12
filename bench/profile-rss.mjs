// Preloaded only in the fixture CLI and its Node children. RSS includes every worker in this process.
import fs from 'node:fs';
import path from 'node:path';
import { isMainThread } from 'node:worker_threads';

if (isMainThread && process.env.BENCH_RSS_DIRECTORY) {
  const samples = [];
  const sample = () => samples.push([Date.now(), process.memoryUsage.rss()]);
  sample();
  setInterval(sample, 25).unref();
  process.once('exit', () => {
    sample();
    const record = { pid: process.pid, command: process.argv[2], maxKiB: process.resourceUsage().maxRSS, samples };
    fs.writeFileSync(path.join(process.env.BENCH_RSS_DIRECTORY, process.pid + '.rss.json'), JSON.stringify(record));
  });
}
