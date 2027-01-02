package coreboundary

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
)

func TestScriptCatchesLaunchButMissesErrorEvent(t *testing.T) {
	checkFileProofs(t, "scripts/publish.ts", "child-process-without-error-listener", evidence.UnheardLaunchFailure, `import { spawn, exec } from "node:child_process";
export function publish(command: string, args: string[]) {
  try {
    const install = spawn("yarn", ["install"], { stdio: "inherit" }); // proven
    install.on("close", code => process.exit(code));
    const build = spawn("make", ["build"]); // proven
    build.once("exit", code => process.exit(code));
    const blank = spawn("");
    blank.on("close", done);
    const invalidCommand = spawn("ma\0ke");
    invalidCommand.on("close", done);
    const invalidArgument = spawn("make", ["build", "bad\x00arg"]);
    invalidArgument.on("close", done);
    const escaped = spawn("make", ["", "literal\\0"]); // proven
    escaped.on("close", done);
    const handled = spawn("yarn", ["install"]);
    handled.on("close", done);
    handled.on("error", fail);
    const wrapper = spawn(command, args, { stdio: "inherit" });
    wrapper.on("close", done);
    const forwarded = spawn("make", args);
    forwarded.on("close", done);
    const shell = spawn("make", ["build"], { shell: true });
    shell.on("close", done);
    const internal = exec("make");
    internal.on("exit", done);
    const ignored = spawn("make");
    build.on("close", done);
  } catch (error) { console.error(error); }
  const plain = spawn("make");
  plain.on("close", done);
  try {
    const unobserved = spawn("make");
    unobserved.on("message", done);
  } catch (error) { console.error(error); }
}`, CheckChildProcesses)
}
