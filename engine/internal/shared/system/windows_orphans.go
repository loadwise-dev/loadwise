// Port of lib/shared/system/windows-orphans.ts.
package system

// killOrphanedDescendants (Windows only: it runs the PowerShell of BuildCleanupScript to stop what a killed process
// left running) is not ported. It exists to clean up after a spawned git, and the Go engine never spawns one: the git
// facts come from Node (see RunGit).
