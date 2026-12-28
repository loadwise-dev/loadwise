import { lookup } from './lookup';
type Group = { enabled: boolean; members: { id: string }[] };
export class Tally {
  current?: { name: string | null };
  run(groups: Group[], out: Map<string, string>) {
    const name = this.current?.name;
    if (!name) return;
    for (const group of groups) {
      if (group.enabled) {
        // Loadwise deep-control-flow: The nested branch is lifted or extracted, so the
        // control structure is shallower.
        this.processMembers(group, out, name);
        out.set('group', 'seen');
      }
      out.set('last', 'seen');
    }
  }

  private processMembers(group: Group, out: Map<string, string>, name: string) {
    for (const member of group.members) {
      if (member.id) {
        out.set(member.id, name);
      }
      out.set('member', member.id);
    }
  }
}
export class Summary {
  current?: { name: string | null };
  run(groups: Group[], out: Map<string, string>) {
    const name = this.current?.name;
    if (!name) return;
    for (const group of groups) {
      if (group.enabled) {
        // Loadwise deep-control-flow: The nested branch is lifted or extracted, so the
        // control structure is shallower.
        this.processMembers(group, out, name);
        out.set('group', 'seen');
      }
      out.set('last', 'seen');
    }
  }

  private processMembers(group: Group, out: Map<string, string>, name: string) {
    for (const member of group.members) {
      if (member.id) {
        out.set(member.id, name);
      }
      out.set('member', member.id);
    }
  }
}
