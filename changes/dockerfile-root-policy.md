---
section: Changed
---

- `dockerfile-runs-as-root` is contextual for the official `postgres`, `mysql`, `mariadb`, `mongo` and `redis` images and for `gitpod/workspace` images, whose entrypoints drop root themselves, and for a final `USER root` stage that installs `gosu`, `su-exec` or `setpriv` and has an `ENTRYPOINT`. `nginx` stays a default finding, since its master process keeps running as root; only an unprivileged image avoids it.
- A final stage whose base name uses build arguments (`FROM release-${SCOPE}`) is checked against the earlier stages the name can select, using the `ARG` defaults, and reports only when one of them runs as root. A base named only by an argument takes its default instead of matching every stage.
