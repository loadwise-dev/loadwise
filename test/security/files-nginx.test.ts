import assert from 'node:assert/strict';
import test from 'node:test';
import path from 'node:path';
import { checkWebServerConfig, isWebServerConfig } from '../../lib/security/files/nginx.js';
import { hasInfrastructureFiles, scanProjectFiles } from '../../lib/security/files/index.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { tempProject } from '../shared/temp-project.js';

function rules(text: string) {
  return checkWebServerConfig(text).map(({ ruleId, line }) => `${ruleId}:${line}`);
}

test('Nginx and Apache configuration paths are recognised', () => {
  for (const file of [
    'nginx.conf',
    'deploy/nginx.prod.conf',
    'docker/nginx/default.conf',
    'etc/nginx/conf.d/app.conf.template',
    'conf.d\\site.conf',
    'sites-available/app.conf',
    'httpd.conf',
    'apache2.conf',
    'public/.htaccess',
  ])
    assert.ok(isWebServerConfig(file), file);
  for (const file of ['app.conf', 'config/redis.conf', 'nginx.md', 'docs/nginx.conf.md', 'htaccess.txt'])
    assert.ok(!isWebServerConfig(file), file);
});

test('directory listing, version tokens and legacy TLS are reported only when enabled', () => {
  const text = [
    'server {',
    '  server_tokens on;',
    '  ssl_protocols TLSv1 TLSv1.1 TLSv1.2;',
    '  location /files/ { autoindex on; }',
    '  location /other/ {',
    '    autoindex off;',
    '  }',
    '  # autoindex on;',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'web-server-version-exposed:2',
    'web-server-legacy-tls:3',
    'web-server-directory-listing:4',
  ]);
  assert.match(checkWebServerConfig(text)[1].message, /TLSv1, TLSv1\.1/);
  assert.deepEqual(
    rules('server_tokens off;\nssl_protocols TLSv1.2 TLSv1.3;\nautoindex_exact_size on;\nlog_format x "autoindex on";'),
    [],
  );
});

test('proxy_pass hosts taken from the request are reported', () => {
  const text = [
    'server {',
    '  listen 80 default_server;',
    '  location / { proxy_pass http://$host$request_uri; }',
    '  location /a { proxy_pass $scheme://$http_x_forwarded_host; }',
    '  location /b { proxy_pass $arg_url; }',
    '  location /c { proxy_pass http://${http_host}/x; }',
    '  location ~ ^/proxy/([^/]+)/(.*)$ { proxy_pass http://$1/$2; }',
    '  location ~* ^/go/(.+)$ { proxy_pass https://$1; }',
    '  location /d { proxy_pass https://sub.$http_host; }',
    '  location /e { proxy_pass http://edge.${host}:8080/path; }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'nginx-proxy-pass-request-host:3',
    'nginx-proxy-pass-request-host:4',
    'nginx-proxy-pass-request-host:5',
    'nginx-proxy-pass-request-host:6',
    'nginx-proxy-pass-request-host:7',
    'nginx-proxy-pass-request-host:8',
    'nginx-proxy-pass-request-host:9',
    'nginx-proxy-pass-request-host:10',
  ]);
  assert.ok(checkWebServerConfig(text).every((finding) => !finding.contextualReason));
  const clean = [
    'upstream api { server 127.0.0.1:3000; }',
    'server {',
    '  location / {',
    '    proxy_pass http://api;',
    '    proxy_set_header Host $host;',
    '  }',
    '  location /x { proxy_pass http://backend:8080$request_uri; }',
    '  location /y { proxy_pass http://example.com/$host; }',
    '  location /q { proxy_pass http://example.com?original=$http_host; }',
    '  location ~ ^/api/(.*)$ { proxy_pass http://api/$1; }',
    '  location ~ ^/svc/(\\w+)/ { proxy_pass http://$1.svc.cluster.local; }',
    '  location /z { proxy_pass http://$1; }',
    '  location /h { proxy_pass http://$hostname:8080; }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(clean), []);
});

test('a $host upstream in a named, non-default server is contextual', () => {
  const [finding] = checkWebServerConfig(
    'server {\n  listen 80;\n  server_name app.example.com;\n  location / { proxy_pass http://$host:8080; }\n}',
  );
  assert.equal(finding.ruleId, 'nginx-proxy-pass-request-host');
  assert.match(finding.contextualReason ?? '', /server_name/);
  const [wildcard] = checkWebServerConfig('server {\n  server_name *.example.com;\n  proxy_pass http://$host;\n}');
  assert.equal(wildcard.contextualReason, undefined);
});

test('credentialed CORS with a wildcard or an unvalidated echoed origin is reported per block', () => {
  const text = [
    'location /a {',
    "  add_header 'Access-Control-Allow-Origin' '*' always;",
    '  add_header Access-Control-Allow-Credentials true always;',
    '}',
    'location /b {',
    '  add_header Access-Control-Allow-Origin $http_origin;',
    '  add_header Access-Control-Allow-Credentials "true";',
    '}',
  ].join('\n');
  assert.deepEqual(rules(text), ['config-cors-credentials-any-origin:2', 'config-cors-credentials-any-origin:6']);
  assert.match(checkWebServerConfig(text)[1].message, /echoes the request origin/);
  const clean = [
    'location /a {',
    '  add_header Access-Control-Allow-Origin *;',
    '}',
    'location /b {',
    '  add_header Access-Control-Allow-Credentials true;',
    '  add_header Access-Control-Allow-Origin https://app.example.com;',
    '}',
    'location /c {',
    '  if ($http_origin ~* "^https://(app|admin)\\.example\\.com$") {',
    '    add_header Access-Control-Allow-Origin $http_origin;',
    '    add_header Access-Control-Allow-Credentials true;',
    '  }',
    '}',
  ].join('\n');
  assert.deepEqual(rules(clean), []);
  const mapped = [
    'map $http_origin $cors { default ""; "~^https://app\\.example\\.com$" $http_origin; }',
    'server { add_header Access-Control-Allow-Origin $cors; add_header Access-Control-Allow-Credentials true; }',
  ].join('\n');
  assert.deepEqual(rules(mapped), []);
});

test('a reflected origin counts as validated only behind an exact or anchored origin check', () => {
  const credentialed = (origin: string) =>
    `add_header Access-Control-Allow-Origin ${origin}; add_header Access-Control-Allow-Credentials true;`;
  const reported = [
    // A presence test, an unanchored regex and a wildcard running into the host admit any site.
    `location /a { if ($http_origin) { ${credentialed('$http_origin')} } }`,
    `location /b { if ($http_origin ~* "example\\.com") { ${credentialed('$http_origin')} } }`,
    `location /c { if ($http_origin ~ ^https://app\\.example\\.com) { ${credentialed('$http_origin')} } }`,
    `location /d { if ($http_origin ~* "^https://.*example\\.com$") { ${credentialed('$http_origin')} } }`,
    `location /e { if ($http_origin ~ "^https://a\\.example\\.com$|evil") { ${credentialed('$http_origin')} } }`,
    // A map that copies any origin, and a map whose output the header does not use.
    `map $http_origin $copy { default $http_origin; }\nserver { ${credentialed('$copy')} }`,
    `map $http_origin $loose { default ""; "~example\\.com" $http_origin; }\nserver { ${credentialed('$loose')} }`,
    `map $http_origin $cors { default ""; "~^https://a\\.example\\.com$" $http_origin; }\nserver { ${credentialed('$http_origin')} }`,
    `server { if ($http_origin !~ "example") { return 403; } ${credentialed('$http_origin')} }`,
  ];
  // A flag whose default is a true value passes a plain test for every origin.
  const truthyDefault = [
    'server {',
    '  set $cors "false";',
    '  if ($http_origin ~* "^https://app\\.example\\.com$") { set $cors "true"; }',
    `  if ($cors) { ${credentialed('$http_origin')} }`,
    '}',
  ].join('\n');
  // The same default written after the location still runs first, in the server block.
  const truthyDefaultAfter = [
    'server {',
    '  location / {',
    '    if ($http_origin ~* "^https://app\\.example\\.com$") { set $cors "true"; }',
    `    if ($cors) { ${credentialed('$http_origin')} }`,
    '  }',
    '  set $cors "false";',
    '}',
  ].join('\n');
  // Wildcards that end the host or the pattern accept every origin.
  const everyOrigin = [
    `location /c { if ($http_origin ~* "^https://.*\\.com$") { ${credentialed('$http_origin')} } }`,
    `location /d { if ($http_origin ~* "^https://[^/]+$") { ${credentialed('$http_origin')} } }`,
    `location /a { if ($http_origin ~* "^https?://.*$") { ${credentialed('$http_origin')} } }`,
    `location /b { if ($http_origin ~* "^https://.*(example\\.com)$") { ${credentialed('$http_origin')} } }`,
    `map $http_origin $any { default ""; "~^https://.+$" $http_origin; }\nserver { ${credentialed('$any')} }`,
  ];
  reported.push(truthyDefault, truthyDefaultAfter, ...everyOrigin);
  for (const text of reported) assert.equal(rules(text).length, 1, text);
  assert.deepEqual(rules(truthyDefault.replace('if ($cors)', 'if ($cors = "true")')), []);
  // An inline option before the anchor, and a map value that cannot equal an origin.
  assert.deepEqual(
    rules(
      `location /a { if ($http_origin ~ "(?i)^https://app\\.example\\.com$") { ${credentialed('$http_origin')} } }`,
    ),
    [],
  );
  assert.deepEqual(
    rules(`map $http_origin $tagged { default "x-$http_origin"; }\nserver { ${credentialed('$tagged')} }`),
    [],
  );
  const validated = [
    `location /a { if ($http_origin = "https://app.example.com") { ${credentialed('$http_origin')} } }`,
    `location /b { if ($http_origin ~* (^https?://([^/]+\\.)*(one|two)\\.com$)) { ${credentialed('$http_origin')} } }`,
    `location /c { if ($http_origin ~ "https?://.*\\.example\\.com(:[0-9]+)?$") { ${credentialed('$http_origin')} } }`,
    // The flag pattern: a variable set only for a listed origin.
    [
      'server {',
      '  set $cors "";',
      '  if ($http_origin ~* "^https://(app|admin)\\.example\\.com$") { set $cors "true"; }',
      `  if ($cors = "true") { ${credentialed('$http_origin')} }`,
      '}',
    ].join('\n'),
    `map $http_origin $allowed { default 0; "~^https://app\\.example\\.com$" 1; }\nserver { if ($allowed) { ${credentialed('$http_origin')} } }`,
    `server { if ($http_origin !~ "^https://app\\.example\\.com$") { return 403; } ${credentialed('$http_origin')} }`,
  ];
  for (const text of validated) assert.deepEqual(rules(text), [], text);
});

test('headers set to values that remove protection are reported', () => {
  const text = [
    'add_header X-Frame-Options ALLOWALL;',
    "add_header Content-Security-Policy \"default-src 'self'; script-src 'self' 'unsafe-eval'\";",
    'add_header X-Frame-Options "ALLOW-FROM https://partner.example.com";',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'config-unsafe-security-header:1',
    'config-unsafe-security-header:2',
    'config-unsafe-security-header:3',
  ]);
  const clean = [
    'add_header X-Frame-Options SAMEORIGIN;',
    "add_header Content-Security-Policy \"script-src 'self' 'wasm-unsafe-eval'; style-src 'unsafe-eval'\";",
    'add_header Content-Security-Policy-Report-Only "script-src \'unsafe-eval\'";',
  ].join('\n');
  assert.deepEqual(rules(clean), []);
  assert.deepEqual(
    rules(
      'add_header X-Frame-Options "ALLOW-FROM https://a.example";\nadd_header Content-Security-Policy "frame-ancestors https://a.example";',
    ),
    [],
  );
});

test('Apache directives are checked with their own grammar', () => {
  const text = [
    '<Directory /var/www/html>',
    '  Options Indexes FollowSymLinks',
    '  Header always set Access-Control-Allow-Origin "*"',
    '  Header always set Access-Control-Allow-Credentials "true"',
    '</Directory>',
    'ServerTokens Full',
    'SSLProtocol all -SSLv3 +TLSv1.1',
    'Header set X-Frame-Options ALLOWALL',
    'SSLProtocol all -SSLv3',
    'SSLProtocol -all +TLSv1.2 +TLSv1',
  ].join('\n');
  assert.deepEqual(rules(text), [
    'web-server-directory-listing:2',
    'config-cors-credentials-any-origin:3',
    'web-server-version-exposed:6',
    'web-server-legacy-tls:7',
    'config-unsafe-security-header:8',
    'web-server-legacy-tls:9',
    'web-server-legacy-tls:10',
  ]);
  const clean = [
    '<Directory /var/www/html>',
    '  Options -Indexes +FollowSymLinks',
    '  Options All -Indexes',
    '  Header set Access-Control-Allow-Origin "*"',
    '</Directory>',
    '# Options Indexes',
    'ServerTokens Prod',
    'SSLProtocol all -SSLv3 -TLSv1 -TLSv1.1',
    'SSLProtocol -all +TLSv1.2 +TLSv1.3',
    'SSLProtocol TLSv1 -TLSv1 +TLSv1.2',
    'Header unset X-Frame-Options',
  ].join('\n');
  assert.deepEqual(rules(clean), []);
});

test('large adversarial input is scanned in linear time', () => {
  assertLinearTime((scale) =>
    checkWebServerConfig(
      '{'.repeat(200_000 * scale) + '"'.repeat(1001) + '${'.repeat(100_000 * scale) + ' a'.repeat(100_000 * scale),
    ),
  );
  assertLinearTime((scale) =>
    checkWebServerConfig(
      'Header set '.repeat(50_000 * scale) + '\n<'.repeat(50_000 * scale) + '\n</x>'.repeat(50_000 * scale),
    ),
  );
  // Deep nesting with many directives inside: no check walks up the block chain per directive.
  assertLinearTime((scale) =>
    checkWebServerConfig(
      'if ($http_origin) {'.repeat(5_000 * scale) + 'add_header a b; proxy_pass http://$host;'.repeat(5_000 * scale),
    ),
  );
});

test('the project scan reads Nginx files and attaches the example', (context) => {
  const root = tempProject(context, { 'deploy/nginx/site.conf': 'server {\n  autoindex on;\n}\n' });
  assert.equal(hasInfrastructureFiles(root), true);
  const finding = scanProjectFiles([root]).findings.find(({ ruleId }) => ruleId === 'web-server-directory-listing');
  assert.equal(finding?.line, 2);
  assert.equal(Reflect.get(Object(finding?.example), 'language'), 'nginx');
});

test('folders above the scanned project do not make its .conf files web-server config', (context) => {
  // Registered first so the folder is left before the temporary project is removed.
  const previous = process.cwd();
  context.after(() => process.chdir(previous));
  const root = tempProject(context, { 'nginx/app/settings/app.conf': 'autoindex on;\n' });
  const project = path.join(root, 'nginx', 'app');
  process.chdir(project);
  assert.equal(hasInfrastructureFiles(project), false);
  assert.deepEqual(scanProjectFiles([project]).findings, []);
});
