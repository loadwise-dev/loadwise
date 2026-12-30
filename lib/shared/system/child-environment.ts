// Only `perf db` may read a connection string. Copying the whole environment for a child process
// would read it too, and no other child needs it, so the copy leaves it out.
// --url-env names an arbitrary variable only for perf db itself. Never read values to guess their type.
const connectionVariable =
  /(?:^|_)(?:(?:DATABASE|DB|POSTGRES|MYSQL|MONGO|MONGODB|REDIS)_(?:URL|URI|PASSWORD)|PGPASSWORD)$/;
function isConnectionVariable(name: string): boolean {
  return connectionVariable.test(process.platform === 'win32' ? name.toUpperCase() : name);
}

/** The parent's environment for a child process, without connection strings, with `overrides` applied. */
export function childEnvironment(overrides?: NodeJS.ProcessEnv): NodeJS.ProcessEnv {
  const environment: NodeJS.ProcessEnv = {};
  for (const name of Object.keys(process.env)) {
    if (!isConnectionVariable(name)) environment[name] = process.env[name];
  }
  return overrides === undefined ? environment : { ...environment, ...overrides };
}
