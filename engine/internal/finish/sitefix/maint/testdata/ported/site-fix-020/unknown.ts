import { lookup } from './lookup';
type Group = { enabled: boolean; members: { id: string }[] };
export class Tally {
  current?: { name: string | null };
  run(groups: Group[], out: Map<string, string>) {
    const name = lookup("name") as any;
    for (const group of groups) {
      if (group.enabled) {
        for (const member of group.members) {
          if (member.id) {
            out.set(member.id, name);
          }
          out.set('member', member.id);
        }
        out.set('group', 'seen');
      }
      out.set('last', 'seen');
    }
  }
}
