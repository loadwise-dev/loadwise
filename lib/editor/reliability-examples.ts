// Reliability examples fall back to performance-examples.ts for rules that moved between checkers.
import { exampleFor as performanceExample } from './performance-examples.js';
import type { FixExample } from './types/fix-example.js';

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const examples: Record<string, { before: string; code: string; note: string }> = {
  'angular-async-effect-callback': {
    before: 'effect(async () => {\n  await ready();\n  load(this.userId());\n});',
    code: 'effect(() => {\n  const id = this.userId();\n  void ready().then(() => load(id));\n});',
    note: 'Read every signal before the first await; reads after it are not tracked.',
  },
  'angular-signal-mutated-in-place': {
    before: 'this.items().push(item);\nthis.items.set(this.items());',
    code: 'this.items.update((items) => [...items, item]);',
    note: 'Signals compare by reference, so write a new array instead of changing the old one.',
  },
  'assignment-in-condition': {
    before: 'if (user.role = "admin") {\n  grantAccess(user);\n}',
    code: 'if (user.role === "admin") {\n  grantAccess(user);\n}',
    note: 'Assigns instead of comparing; review that no later code needs the assigned value.',
  },
  'async-array-predicate': {
    before: 'const readyJob = jobs.find(async (job) => isReady(job));',
    code: 'let readyJob;\nfor (const job of jobs) {\n  if (!(await isReady(job))) continue;\n  readyJob = job;\n  break;\n}',
    note: 'Await each check and stop at the first match. Array.find treats every returned promise as truthy.',
  },
  'async-promise-executor': {
    before: 'const order = new Promise(async (resolve) => {\n  resolve(await loadOrder(id));\n});',
    code: 'const order = loadOrder(id);',
    note: 'Use the promise returned by loadOrder so its rejection reaches the caller.',
  },
  'browser-not-closed': {
    before: 'const browser = await chromium.launch();\nawait run(browser);\nawait browser.close();',
    code: 'const browser = await chromium.launch();\ntry {\n  await run(browser);\n} finally {\n  await browser.close();\n}',
    note: 'A failed run leaves the browser process running.',
  },
  'child-process-without-error-listener': {
    before: "const child = spawn('convert', [input, output]);",
    code: "const child = spawn('convert', [input, output]);\nchild.on('error', (error) => {\n  logger.error({ err: error }, 'convert failed to start');\n});",
    note: "Without an 'error' listener a failed spawn throws an uncaught exception and crashes the process.",
  },
  'crlf-unsafe-line-split': {
    before:
      "const lines = fs.readFileSync(path, 'utf8').split('\\n');\nconst start = lines.indexOf('## [Unreleased]');",
    code: "const lines = fs.readFileSync(path, 'utf8').split(/\\r?\\n/);\nconst start = lines.indexOf('## [Unreleased]');",
    note: "With CRLF line endings terminated lines keep a trailing '\\r', so the exact match never finds the heading.",
  },
  'db-pool-client-not-released': {
    before: 'const client = await pool.connect();\nawait readOrders(client);\nclient.release();',
    code: 'const client = await pool.connect();\ntry {\n  await readOrders(client);\n} finally {\n  client.release();\n}',
    note: 'A failure before release can leave one of the pool connections checked out.',
  },
  'discarded-file-write-count': {
    before: 'for (const chunk of chunks) {\n  await handle.write(chunk);\n}',
    code: "for (const chunk of chunks) {\n  const { bytesWritten } = await handle.write(chunk);\n  if (bytesWritten !== chunk.byteLength) throw new Error('Short write');\n}",
    note: 'Report a short write when the caller expects one attempt. To finish the chunk, retry only the unwritten bytes and handle zero progress.',
  },
  'error-logged-without-stack': {
    before: 'try {\n  await sync();\n} catch (error) {\n  logger.error(error.message);\n}',
    code: "try {\n  await sync();\n} catch (error) {\n  logger.error({ err: error }, 'sync failed');\n}",
    note: 'Pass the error itself so the logger records the stack.',
  },
  'error-rethrown-without-cause': {
    before: "try {\n  await saveOrder(order);\n} catch (error) {\n  throw new Error('Order not saved');\n}",
    code: "try {\n  await saveOrder(order);\n} catch (error) {\n  throw new Error('Order not saved', { cause: error });\n}",
    note: 'The cause keeps the original message and stack reachable.',
  },
  'expo-env-missing-prefix': {
    before: "import { Text } from 'react-native';\nconst apiUrl = process.env.API_URL;",
    code: "import { Text } from 'react-native';\nconst apiUrl = process.env.EXPO_PUBLIC_API_URL;",
    note: 'Expo inlines only EXPO_PUBLIC_ variables into the app; never give that prefix to a secret.',
  },
  'file-handle-not-closed': {
    before: 'const handle = await open(path);\nawait handle.stat();\nawait handle.close();',
    code: 'const handle = await open(path);\ntry {\n  await handle.stat();\n} finally {\n  await handle.close();\n}',
    note: 'An error before close() leaks the file descriptor.',
  },
  'interval-not-cleared': {
    before: 'function start() {\n  setInterval(poll, 1000);\n}',
    code: 'function start() {\n  const timer = setInterval(poll, 1000);\n  return () => clearInterval(timer);\n}',
    note: 'Keep the handle so the owner can stop the timer.',
  },
  'invalid-typeof-comparison': {
    before: 'if (typeof value === "strnig") {\n  value = value.trim();\n}',
    code: 'if (typeof value === "string") {\n  value = value.trim();\n}',
    note: "'strnig' looks like a misspelling of 'string', so the branch never ran.",
  },
  'lit-state-mutated-in-place': {
    before: 'this.items.push(item);',
    code: 'this.items = [...this.items, item];',
    note: 'Lit compares by reference; assign a new value or call this.requestUpdate().',
  },
  'loop-index-past-length': {
    before: 'for (let i = 0; i <= items.length; i++) {\n  use(items[i]);\n}',
    code: 'for (let i = 0; i < items.length; i++) {\n  use(items[i]);\n}',
    note: 'Valid indexes stop at length - 1.',
  },
  'lossy-same-file-text-rewrite': {
    before: "const text = readFileSync(file, 'utf8');\nwriteFileSync(file, text.replace(oldText, newText));",
    code: "const text = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(readFileSync(file));\nwriteFileSync(file, text.replace(oldText, newText));",
    note: 'For UTF-8 inputs, reject invalid bytes before writing and keep an existing byte order mark.',
  },
  'mysql-session-on-pool': {
    before: "await pool.query('START TRANSACTION');\nawait updateOrders(pool);\nawait pool.query('COMMIT');",
    code: "const connection = await pool.getConnection();\nlet reusable = true;\ntry {\n  await connection.query('START TRANSACTION'); await updateOrders(connection); await connection.query('COMMIT');\n} catch (error) { await connection.query('ROLLBACK').catch(() => { reusable = false; }); throw error; }\nfinally { if (reusable) connection.release(); else connection.destroy(); }",
    note: 'Run the whole transaction on one checked-out connection; destroy it instead if the rollback fails.',
  },
  'nan-comparison': {
    before: 'if (value === NaN) {\n  value = 0;\n}',
    code: 'if (Number.isNaN(value)) {\n  value = 0;\n}',
    note: 'NaN is never equal to anything, itself included.',
  },
  'next-server-env-in-client': {
    before: "'use client';\nconst url = process.env.API_URL;",
    code: "'use client';\nconst url = process.env.NEXT_PUBLIC_API_URL;",
    note: 'Next.js only inlines NEXT_PUBLIC_ variables into the browser bundle.',
  },
  'parse-failure-resets-file': {
    before:
      "let entries = [];\ntry {\n  entries = JSON.parse(fs.readFileSync(file, 'utf8'));\n} catch {}\nfs.writeFileSync(file, JSON.stringify([...entries, entry]));",
    code: "let entries = [];\ntry {\n  entries = JSON.parse(fs.readFileSync(file, 'utf8'));\n} catch (error) {\n  if (error.code !== 'ENOENT') throw error; }\nfs.writeFileSync(file, JSON.stringify([...entries, entry]));",
    note: 'A file that fails to parse would be overwritten with the default, losing everything it held.',
  },
  'pg-advisory-lock-session': {
    before: "await pool.query('SELECT pg_advisory_lock($1)', [key]);\nawait updateOrders();",
    code: "const client = await pool.connect();\ntry { await client.query('SELECT pg_advisory_lock($1)', [key]); await updateOrders(); }\nfinally {\n  try { await client.query('SELECT pg_advisory_unlock($1)', [key]); }\n  catch (error) { client.release(true); throw error; }\n  client.release(); }",
    note: 'Use the same PostgreSQL connection for the lock and its cleanup.',
  },
  'pg-listen-session': {
    before: "await pool.query('LISTEN jobs');",
    code: "const client = await pool.connect();\ntry { await client.query('LISTEN jobs'); await listenUntilStopped(client); }\nfinally {\n  try { await client.query('UNLISTEN jobs'); }\n  catch (error) { client.release(true); throw error; }\n  client.release(); }",
    note: 'Retain the client until the listener stops, then unsubscribe before returning it.',
  },
  'pool-without-connection-timeout': {
    before: 'const pool = new Pool({ connectionString });',
    code: 'const pool = new Pool({ connectionString, connectionTimeoutMillis: 5000 });',
    note: 'The default of 0 waits forever for a connection; pick a timeout that suits your slowest healthy checkout.',
  },
  'query-runner-not-released': {
    before: 'const runner = dataSource.createQueryRunner();\nawait runner.connect();',
    code: 'const runner = dataSource.createQueryRunner();\ntry {\n  await runner.connect();\n} finally {\n  await runner.release();\n}',
    note: 'An unreleased runner holds a pooled connection.',
  },
  'react-async-effect-callback': {
    before: 'useEffect(async () => {\n  await load();\n}, []);',
    code: 'useEffect(() => {\n  load().catch(reportError);\n}, []);',
    note: 'The effect callback must return nothing or a cleanup function, not a promise.',
  },
  'react-effect-sets-state-every-render': {
    before: 'useEffect(() => {\n  setItems([...items, next]);\n});',
    code: 'useEffect(() => {\n  setItems((previous) => [...previous, next]);\n}, [next]);',
    note: 'Without a dependency array the effect runs after every render, and each run renders again. Keep `next` stable (a primitive or memoised value) or the loop continues.',
  },
  'react-list-missing-key': {
    before: 'rows.map((row) => <li>{row.name}</li>)',
    code: 'rows.map((row) => <li key={row.id}>{row.name}</li>)',
    note: 'A stable key lets React match items between renders.',
  },
  'react-state-mutated-in-place': {
    before: 'items.push(item);\nsetItems(items);',
    code: 'setItems([...items, item]);',
    note: 'React skips the render when the setter receives the same reference.',
  },
  'same-file-stream-truncation': {
    before: 'await pipeline(createReadStream(filename), createWriteStream(filename));',
    code: "await pipeline(createReadStream(filename), createWriteStream(tempPath, { flags: 'wx' }));\nawait rename(tempPath, filename);",
    note: 'Choose a unique temporary path beside the source. Decide how to preserve metadata and clean up the temporary file if processing or replacement fails.',
  },
  'solid-async-effect-callback': {
    before: 'createEffect(async () => {\n  await ready();\n  load(userId());\n});',
    code: 'createEffect(() => {\n  const id = userId();\n  void ready().then(() => load(id));\n});',
    note: 'Read every signal before the first await, or use createResource for async data.',
  },
  'solid-effect-writes-read-signal': {
    before: 'createEffect(() => setTotal(total() + price()));',
    code: 'const total = createMemo(() => base() + price());',
    note: 'Derive the value with createMemo instead of writing back a signal the effect reads.',
  },
  'solid-signal-mutated-in-place': {
    before: 'items().push(item);\nsetItems(items());',
    code: 'setItems([...items(), item]);',
    note: 'Signals compare by reference, so set a new array instead of changing the old one.',
  },
  'sql-insert-truncated-at-semicolon': {
    before:
      'const inserts = /INSERT INTO orders VALUES ([\\s\\S]*?);/gi;\nwhile ((match = inserts.exec(dump)) !== null) {\n  const values = match[1]; // stops inside a quoted semicolon\n}',
    code: '// Use your SQL dialect parser to read complete statements and literal values.\nfor (const insert of readInsertStatements(dump)) {\n  importRows(insert.rows);\n}',
    note: 'A semicolon inside a quoted value ends the regular expression match early and drops the rest of the row.',
  },
  'svelte-async-effect-callback': {
    before: '$effect(async () => {\n  await ready();\n  load(userId);\n});',
    code: '$effect(() => {\n  const id = userId;\n  void ready().then(() => load(id));\n});',
    note: 'Read the state before the first await; reads after it are not tracked.',
  },
  'swallowed-error': {
    before: 'try {\n  await saveOrder(order);\n} catch {}\nnotifyCustomer(order);',
    code: 'try {\n  await saveOrder(order);\n} catch (error) {\n  throw new OrderNotSavedError(order.id, { cause: error });\n}',
    note: 'Handle, rethrow or report the error so the code after the try does not run as if it succeeded.',
  },
  'switch-not-exhaustive': {
    before: 'switch (status) {\n  case "paid": return 1;\n  case "open": return 2;\n}',
    code: 'switch (status) {\n  case "paid": return 1;\n  case "open": return 2;\n  default: throw new Error(status);\n}',
    note: 'Add the missing cases, or a default that throws so a new member cannot fall through unnoticed.',
  },
  'test-cleanup-after-await': {
    before: "const child = spawn('node', ['worker.js']);\nawait once(child.stdout, 'data');\nchild.kill();",
    code: "const child = spawn('node', ['worker.js']);\nt.after(() => child.kill());\nawait once(child.stdout, 'data');",
    note: 'Register cleanup before waiting, so a rejection cannot leave the worker running.',
  },
  'throw-non-error': {
    before: "throw 'order not found';",
    code: "throw new Error('order not found');",
    note: 'An Error carries a stack trace; a thrown string or object does not.',
  },
  'uncaught-exception-continues': {
    before: "process.on('uncaughtException', (error) => {\n  logger.error(error);\n});",
    code: "process.on('uncaughtException', (error) => {\n  logger.error(error);\n  logger.flush(() => process.exit(1));\n});",
    note: 'The process is in an unknown state after an uncaught exception; flush logs, then exit non-zero.',
  },
  'unchecked-json-cast': {
    before: 'const order = req.body as OrderInput;',
    code: 'const order = OrderInput.parse(req.body);',
    note: 'A zod (or similar) schema rejects a body with missing or wrongly typed fields before the handler uses it.',
  },
  'unguarded-boundary-access': {
    before: 'const email = req.body.user.email;',
    code: 'const email = req.body.user?.email;',
    note: 'The read now yields undefined instead of throwing when user is missing. Add `?? default` or answer with a 400 when the input is required.',
  },
  'unreachable-code': {
    before: 'function total(items) {\n  return sum(items);\n  cleanup();\n}',
    code: 'function total(items) {\n  return sum(items);\n}',
    note: 'The statements after the exit are deleted; review that nothing there was needed.',
  },
  'vite-env-missing-prefix': {
    before: 'const apiUrl = import.meta.env.API_URL;',
    code: 'const apiUrl = import.meta.env.VITE_API_URL;',
    note: 'Vite exposes only VITE_ variables on import.meta.env; never give that prefix to a secret.',
  },
  'vue-async-effect-callback': {
    before: 'watchEffect(async () => {\n  await ready();\n  load(userId.value);\n});',
    code: 'watch(userId, async (id) => {\n  await ready();\n  load(id);\n});',
    note: 'Read refs before the first await, or watch explicit sources.',
  },
};

// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
const polyglot: Record<string, FixExample> = {
  'csharp-async-void': {
    language: 'csharp',
    code: 'async Task SaveAsync() { await store.SaveAsync(); }\nawait SaveAsync();',
    note: 'Await the returned task so callers can observe errors. Preserve signatures required by event handlers.',
  },
  'csharp-disposable-without-using': {
    language: 'csharp',
    code: 'using (var stream = File.OpenRead(path))\n{\n    ReadHeader(stream);\n}',
    note: 'Dispose a resource in the scope that owns it, once the last operation has completed.',
  },
  'csharp-sync-task-wait-in-async': {
    language: 'csharp',
    code: 'var result = await pendingTask;',
    note: 'Preserve cancellation and timeout behavior if the original wait had a deadline.',
  },
  'go-defer-before-error-check': {
    language: 'go',
    code: 'resp, err := client.Do(req)\nif err != nil { return err }\ndefer resp.Body.Close()\nreturn process(resp.Body)',
    note: 'Check for a successful response before accessing its body.',
  },
  'go-error-discarded': {
    language: 'go',
    code: 'count, err := strconv.Atoi(value)\nif err != nil { return err }\nreturn updateCount(count)',
    note: 'Handle the failure before using the result, or return it to the caller.',
  },
  'go-http-call-without-deadline': {
    language: 'go',
    code: 'ctx, cancel := context.WithTimeout(incoming.Context(), timeout)\ndefer cancel()\nreq, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)\nif err != nil { return err }\nresp, err := client.Do(req)\nif err != nil { return err }\ndefer resp.Body.Close()\nreturn process(resp.Body)',
    note: 'Set a timeout within the caller’s budget and keep the context active while reading the response.',
  },
  'go-http-response-body-not-closed': {
    language: 'go',
    code: 'resp, err := client.Do(req)\nif err != nil { return nil, err }\ndefer resp.Body.Close()\nreturn io.ReadAll(resp.Body)',
    note: 'Close the body on every return. Only buffer responses of a known, manageable size.',
  },
  'go-sql-rows-leaked': {
    language: 'go',
    code: 'rows, err := db.QueryContext(ctx, query)\nif err != nil { return false, err }\ndefer rows.Close()\nif rows.Next() { return true, nil }\nreturn false, rows.Err()',
    note: 'Close the rows even when the first match ends iteration early.',
  },
  'go-sql-rows-unchecked-err': {
    language: 'go',
    code: 'defer rows.Close()\nfor rows.Next() {\n    if err := rows.Scan(&value); err != nil { return err }\n    consume(value)\n}\nreturn rows.Err()',
    note: 'After a successful query, check both individual scans and any error that stopped iteration.',
  },
  'java-resource-without-try': {
    language: 'java',
    code: 'try (InputStream input = Files.newInputStream(path)) {\n    readHeader(input);\n}',
    note: 'Use try-with-resources when the current method owns the stream.',
  },
  'java-shared-date-format': {
    language: 'java',
    code: 'DateTimeFormatter formatter = DateTimeFormatter.ISO_LOCAL_DATE;\nString text = formatter.format(localDate);',
    note: 'Use an immutable formatter. Verify the pattern, locale and time zone against the required output.',
  },
  'kotlin-run-blocking-in-suspend': {
    language: 'kotlin',
    code: 'suspend fun loadName(): String = client.fetchName()',
    note: 'Call suspending APIs directly. Move genuinely blocking I/O to an appropriate dispatcher.',
  },
  'python-bare-except': {
    language: 'python',
    code: 'try:\n    number = int(value)\nexcept ValueError:\n    report_invalid_number(value)',
    note: 'Catch the expected exception and handle it locally. Unexpected errors and shutdown signals can propagate.',
  },
  'python-file-not-closed': {
    language: 'python',
    code: 'with open(path, encoding="utf-8") as source:\n    return source.read()',
    note: 'Keep the original mode and encoding. Finish reading before leaving the context.',
  },
  'python-mutated-mutable-default': {
    language: 'python',
    code: 'def collect(item, items=None):\n    if items is None:\n        items = []\n    items.append(item)\n    return items',
    note: 'Create a fresh list only when the caller omits it. Use a separate sentinel if None has its own meaning.',
  },
  'python-requests-without-timeout': {
    language: 'python',
    code: 'response = requests.get(url, timeout=(connect_timeout, read_timeout))',
    note: 'Choose connect and read timeouts that fit the retry policy. These do not bound the total request time.',
  },
  'python-swallowed-exception': {
    language: 'python',
    code: 'try:\n    save(record)\nexcept OSError as error:\n    raise RuntimeError("Save failed") from error',
    note: 'Handle only expected failures here and retain the cause when propagating an error.',
  },
  'rust-blocking-std-in-async': {
    language: 'rust',
    code: 'let contents = tokio::fs::read(path).await?;',
    note: 'For a Tokio runtime with file support enabled. Use the equivalent API for your executor.',
  },
  'rust-mutex-guard-across-await': {
    language: 'rust',
    code: 'let snapshot = {\n    let guard = state.lock()?;\n    guard.snapshot()\n};\nsend(snapshot).await?;',
    note: 'Take an owned snapshot and release the lock before suspending. Check that intervening updates are acceptable.',
  },
  'rust-unwrap-in-production': {
    language: 'rust',
    code: 'let count = value.parse::<usize>()?;',
    note: 'Propagate the error from a compatible Result. Handle a missing Option explicitly when the caller needs a reason.',
  },
};

const scriptLanguages = ['javascript', 'javascriptreact', 'typescript', 'typescriptreact'];

function exampleFor(ruleId: string, languageId: string, message = ''): FixExample | undefined {
  if (Object.hasOwn(polyglot, ruleId)) {
    const example = polyglot[ruleId];
    return languageId === example.language ? { ...example } : undefined;
  }
  if (!Object.hasOwn(examples, ruleId)) return performanceExample(ruleId, languageId, message);
  if (!scriptLanguages.includes(languageId)) return;
  const { before, code, note } = examples[ruleId];
  return { language: languageId.startsWith('typescript') ? 'typescript' : 'javascript', before, code, note };
}

export { exampleFor };
