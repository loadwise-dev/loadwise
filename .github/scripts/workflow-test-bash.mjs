import fs from 'node:fs';

// Windows can resolve bare bash to the WSL launcher, but the fixtures pass native Windows paths.
const gitForWindows = 'C:/Program Files/Git/bin/bash.exe';

export function workflowTestBash(
  configured = process.env.LOADWISE_TEST_BASH,
  platform = process.platform,
  exists = fs.existsSync,
) {
  return configured || (platform === 'win32' && exists(gitForWindows) ? gitForWindows : 'bash');
}
