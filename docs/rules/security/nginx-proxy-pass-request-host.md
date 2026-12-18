---
id: nginx-proxy-pass-request-host
title: nginx-proxy-pass-request-host
description: "An Nginx proxy_pass takes its upstream host from a client-sent value such as $http_host or a query argument."
checker: security
group: "Rules"
impact: high
fixable: manual
related: [ssrf-request-url]
---

## What it flags

An Nginx `proxy_pass` whose upstream host is a variable the client controls: `$host`, `$http_host`, any other `$http_*` header, `$arg_*` query arguments or `$cookie_*` values, with or without a scheme (`proxy_pass $scheme://$http_x_forwarded_host`, `proxy_pass $arg_url`). A numbered capture of a regex `location` that forms the whole host (`location ~ ^/go/(.+)$ { proxy_pass https://$1; }`) counts too, because it holds part of the request path. The client can then make Nginx forward requests to internal services or arbitrary hosts. [OWASP: SSRF](https://owasp.org/www-community/attacks/Server_Side_Request_Forgery)

Variables in the path only (`proxy_pass http://backend$request_uri`) and `proxy_set_header Host $host` are not reported. A `$host` or `$http_host` upstream in a server block that lists only literal `server_name` values and is not marked `default_server` is reported as contextual, because Nginx routes only matching Host values there unless the block is the default server for its port.

```nginx
location /api/ {
  proxy_pass http://api_upstream;
  proxy_set_header Host $host;
}
```

No automatic fix: a human decides.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "nginx-proxy-pass-request-host": "off" }
}
```
