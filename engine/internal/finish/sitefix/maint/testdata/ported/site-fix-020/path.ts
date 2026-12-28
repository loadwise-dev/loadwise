import { lookup } from './lookup';
type Group = { enabled: boolean; members: { id: string }[] };
export class Tally {
  current?: { name: string | null };
  run(groups: Group[], out: Map<string, string>) {
    if (!this.current?.name) return;
    for (const group of groups) {
      if (group.enabled) {
        for (const member of group.members) {
          if (member.id) {
            out.set(member.id, this.current.name);
          }
          out.set('member', member.id);
        }
        out.set('group', 'seen');
      }
      out.set('last', 'seen');
    }
  }
}
