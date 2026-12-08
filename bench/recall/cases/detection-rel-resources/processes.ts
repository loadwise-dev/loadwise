// Build helpers that start package-manager processes. Positives never handle a failed spawn; negatives listen for 'error' or run synchronously.
import spawn from 'cross-spawn';

export function installDependencies(directory: string): void {
  const child = spawn('npm', ['install'], { cwd: directory }); // expect: child-process-without-error-listener
  child.on('exit', (code) => console.log(`npm install exited with ${code}`));
}

export function startWatcher(directory: string): void {
  spawn('npm', ['run', 'watch'], { cwd: directory, stdio: 'inherit' }); // expect: child-process-without-error-listener
}

export function buildPackage(directory: string, onFailure: (error: Error) => void): void {
  const child = spawn('npm', ['run', 'build'], { cwd: directory }); // clean: child-process-without-error-listener
  child.on('error', onFailure);
}

export function auditPackage(directory: string): number | null {
  return spawn.sync('npm', ['audit'], { cwd: directory }).status; // clean: child-process-without-error-listener
}
