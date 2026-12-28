package main

import "testing"

// Files appear in ignored folders all the time. A stored scan must not depend on them, not even on a config there.
func TestAFileInAnIgnoredFolderKeepsTheStoredResult(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.write(".gitignore", "logs/\ntmp/\n*.local\n")
	fixture.write("package.json", `{"name":"fixture","version":"1.0.0","private":true,"devDependencies":{"typescript":"5.9.2"}}`+"\n")
	fixture.write("tsconfig.shared.json", `{"compilerOptions":{"target":"es2022"}}`+"\n")
	fixture.write("logs/today/app.log", "started\n")
	fixture.write("tmp/upload/a.txt", "a\n")
	fixture.commit()
	arguments := []string{"--only", "maint", "--all-findings"}

	fixture.settled(arguments...)
	fixture.write("logs/today/next.log", "started again\n")
	fixture.write("tmp/upload/tsconfig.json", `{"extends":"../../tsconfig.shared.json"}`+"\n")
	fixture.mustReplay(arguments...)

	fixture.write("app/tsconfig.json", `{"extends":"../tsconfig.shared.json","include":["src"]}`+"\n")
	fixture.mustScan(arguments...)
}
