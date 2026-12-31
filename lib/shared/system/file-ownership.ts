import fs from 'node:fs';

export interface FileOwnership {
  mode: number;
  owner?: { uid: number; gid: number };
}

// The replacement is a new file, so a run as root, common in containers, would take the file from its owner.
export function applyOwnership(descriptor: number, { mode, owner }: FileOwnership): void {
  const current = owner && fs.fstatSync(descriptor);
  if (current && (current.uid !== owner.uid || current.gid !== owner.gid)) {
    try {
      fs.fchownSync(descriptor, owner.uid, owner.gid);
    } catch {
      // Only root can give a file away, and some filesystems and containers refuse even that.
    }
  }
  // Changing the owner can clear mode bits, so the mode comes last.
  fs.fchmodSync(descriptor, mode);
}

export function ownershipOf({ mode, uid, gid }: fs.Stats): FileOwnership {
  return { mode: mode & 0o7777, owner: { uid, gid } };
}
