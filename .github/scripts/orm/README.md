# Weekly ORM compatibility checks

The scheduled job runs the pinned controls in `samples.mjs` and each distinct `latest` and `next` version published for the same package. A missing `next` tag is normal. Failure to retrieve the tags fails the job even when the pinned checks pass.

Each version gets a temporary project. The job installs the library with lifecycle scripts and executable links disabled. The checkout's compiler checks synthetic TypeScript files without emitting JavaScript. Loadwise checks just those files. The library provides type declarations and the samples never connect to a service.

For a failure, use the package version and sample file in the log. First check whether the example still type-checks. If the library changed its API, add an example for the new API and keep the older version covered. When the example is valid, investigate the missing rule before changing the assertion.

The controls come from the 23 December 2026 compatibility review and the repository's ORM integration project. `contract.d.ts` is the generated declaration from that review's Prisma 8.0.1 example project, `prisma-8-fixture/src/prisma/contract.d.ts`, formatted with Prettier. It describes the synthetic User and Post models. The actual runtime and query types come from the installed Prisma packages.

The SQLite examples use `sqlite-contract.ts` to declare a Post model with Prisma's own `defineContract` API. The pinned 8.0.1 early-access package exercises the SQLite client without a PostgreSQL namespace. The transaction controls distinguish an update through the outer client from one through the transaction client.
