const contractsUsage = `Usage:
  loadwise rel contracts [--changed-since <git-ref>] [--json] [--min-impact <level>] [--ignore <rule-id>] [--workspace <name|path>] [--loadwise-config <file>]

Compares the working tree with the merge base of <git-ref> (default HEAD) and flags changes that break API clients:
  OpenAPI/Swagger JSON or YAML, GraphQL SDL, Protobuf, statically composed tRPC routers, and NestJS controller @Body and return classes.
Removed or required-now inputs behind a version bump (a new /v2 next to a kept /v1) are not flagged.
Reads files and git history only; never uses the network.
Exit codes: 0 no breaking changes, 1 breaking changes found, 2 incomplete comparison or invalid input/configuration.`;

export { contractsUsage };
