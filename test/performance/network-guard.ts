// Preloaded with --import through NODE_OPTIONS, so every Node child inherits it: any socket connect, or a read of the
// URL variable from package code, is reported on stderr. A parent that captures a child's stderr without printing it
// would hide the report, so it is also appended to the file LOADWISE_NETWORK_GUARD_LOG names.
import fs from 'node:fs';
import net from 'node:net';
import path from 'node:path';
import tls from 'node:tls';

const packageRoot = path.resolve(import.meta.dirname, '../..').replaceAll('\\', '/');
const watchedVariable = 'DATABASE_URL';
const violationLog = process.env.LOADWISE_NETWORK_GUARD_LOG;

function report(what: string) {
  const line = '\nI1-VIOLATION ' + what + '\n';
  fs.writeSync(2, line);
  if (violationLog) fs.appendFileSync(violationLog, line);
}

net.Socket.prototype.connect = function blockedConnect() {
  report('net connect');
  throw new Error('Network access is disabled in this test.');
};
tls.connect = function blockedTlsConnect() {
  report('tls connect');
  throw new Error('Network access is disabled in this test.');
};

// Node copies the environment for child processes; only reads made by this package's own code
// count.
const selfFile = import.meta.filename.replaceAll('\\', '/');
/** The package frame that read the variable, so the report names the site; undefined for Node's own reads. */
function packageCaller() {
  const frames = (new Error().stack ?? '').split('\n').slice(1);
  const caller = frames.find((frame) => !frame.replaceAll('\\', '/').includes(selfFile));
  const byPackage = caller?.replaceAll('\\', '/').includes(packageRoot) && !caller.includes('node_modules');
  return byPackage ? caller?.trim() : undefined;
}

const environment = process.env;
process.env = new Proxy(environment, {
  get(target, key) {
    const caller = key === watchedVariable ? packageCaller() : undefined;
    if (caller) report('env read of ' + watchedVariable + ' ' + caller);
    return Reflect.get(target, key);
  },
  set(target, key, value) {
    Reflect.set(target, key, value);
    return true;
  },
});
