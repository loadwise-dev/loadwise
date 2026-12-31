// Package plan builds the engine requests `loadwise check` sends before any analysis runs, from its command line and
// working directory alone: the source child's first markup scan, the source child's first program request and the
// maint child's scan.
//
// That covers preparing and batching the source scan, sizing the worker and child budget, and the markup and
// maintainability scans. Command-line parsing, settings, child selection, file listing and config parsing come from
// the sibling packages lwconfig, workspace, files and tsconfig.
//
// Only the first program request is planned: every later one depends on what the engine reported for the earlier
// ones (the files it scanned), which a plan cannot know.
package plan
