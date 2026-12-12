# Reducer and service-loop scope review

At Loadwise `571880356`, the [saved scores](../scores.json) recorded seven true positives, three false positives and one missed positive for `perf/reduce-copy-accumulator`. They recorded five true positives, one false positive and four missed positives for `perf/service-query-in-loop`. These are the saved measurements. The focused checks below leave the score files and labels intact.

All 17 checkout revisions matched the [manifest](../manifest.json). The source text at the 29 reducer and 13 service-loop labels matched the corresponding Git blobs after line-ending normalization. A JavaScript-engine replay using just the labelled files in each project confirmed the following cases. Missing imports in these small programs can change type information, so use a full pinned run for measurement.

## Growing arrays in UI code

The saved reducer miss is [Ghost](../labels/Ghost.json) `613506b5c`, `apps/shade/src/components/patterns/filters.tsx:1069`. The previous analyzer found the accumulator spread in `flattenFields` and marked it contextual because the module contains JSX. The score counts default findings only. The display limit in `renderPickerGroup` applies after flattening. It does not limit the work in `getFieldsMap` or the selectable-fields calculation.

The earlier reports from 16 pinned repositories contained 29 UI-context reducer findings. Of those, 15 copied an array with a spread. Only the Ghost site directly spread a second array from the current item. An isolated check of the original field type alias and flattening helpers with minimal field interfaces reproduced the default finding after the change.

The [grouped-array regression](../../../test/performance/collections/collections-bounded-reducer.test.ts) checks the same pattern in JSX and a server module next to a private accumulator that appends rows. The UI exception now requires variable-length array types for both the collection and the nested spread, with the latter taken from the current item or a direct property of it. The controls keep tuple inputs, untyped fields, unrelated spreads, single-item appends and fixed array literals contextual. The types allow growth without proving a particular runtime cost. A full run with all pins is still needed to measure the change.

A full performance scan of the pinned Ghost checkout checked 7,076 files and returned 389 findings. The only difference from the earlier Ghost performance report was that the reducer at line 1069 moved from contextual to default. It has no generated edit. This comparison covers Ghost alone.

## Where an input bound needs evidence

- [Directus](../labels/directus.json) `db8d476e8`, `api/src/services/meta.ts:37`. The metadata option validator allows two distinct names. The sanitizer also accepts arrays and comma-separated entries. The service accepts an untyped query. Check both the number of keys and the number of iterations before inferring a cost from the allowed names.
- [Novu](../labels/novu.json) `ced3a4569`, `conditions-filter.usecase.ts:116`. Processing can stop at the first match, but the command or step supplies the filters. The reducer copies every previously processed collection when the search continues.
- [Outline](../labels/outline.json) `ee3c88bc1`, `ExtensionManager.ts:183`. The constructor and `setEditable` receive arrays of extensions. Neither method enforces a fixed extension count.
- [Twenty](../labels/twenty.json) `bfd5b1653`, `application-registration-asset.service.ts:66`. The helper returns manifest gallery images or screenshots. It does not limit their count. A small typical gallery cannot establish a static maximum.

Keep the labels for human review. The historical [repository-read replay](service-loop-read-provenance.md) and [overload replay](service-loop-overload-replay.md) show why service-loop detection also needs the caller's dependency graph. The focused library, overload, Payload and MikroORM tests check helper provenance alongside in-memory and batched alternatives. Missing helper dependencies in an isolated file cannot establish a current false negative.
