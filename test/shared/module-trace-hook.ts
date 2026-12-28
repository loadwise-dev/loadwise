// Loaded with --import by kept-commands-load.test.ts: appends the URL of every module a process loads to the file
// LOADWISE_MODULE_TRACE names, `require` included.
import fs from 'node:fs';
import { registerHooks } from 'node:module';

const traceFile = process.env.LOADWISE_MODULE_TRACE;

if (traceFile)
  registerHooks({
    load(url, context, nextLoad) {
      fs.appendFileSync(traceFile, url + '\n');
      return nextLoad(url, context);
    },
  });
