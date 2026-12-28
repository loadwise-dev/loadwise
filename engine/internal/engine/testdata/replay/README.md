# Recorded analyzer cases

Every call the TypeScript engine's tests made to an analyzer, with the project it saw and what it reported.
`../../replay_test.go` replays them all against the Go engine.

- `<checker>.jsonl.gz`: one case per line, sorted by name. `blobs.jsonl.gz` holds the longer file texts once.
- `known-gaps.json`: the cases the Go engine does not reproduce, each with the reason. The test fails for a mismatch
  that is not listed and for a listed case that now passes.
- Fake keys and tokens are stored split by U+27C2, so secret scanning does not take them for real ones. The test joins
  them again.

```
cd engine && go test -trimpath ./internal/engine -run TestReplayRecordedCases
```

`LOADWISE_REPLAY_REPORT=<file>` writes every unlisted mismatch to a file.

## Changing the expected side

For an intended change of what a rule reports, `-update` rewrites the expected findings of the mismatching cases from
the Go output:

```
go test -trimpath ./internal/engine -run TestReplayRecordedCases -args -update
```

## Where the cases came from

They were recorded from the last commit that had the TypeScript engine. They are now changed with `-update` or by hand;
the script that recorded them went with that engine.
