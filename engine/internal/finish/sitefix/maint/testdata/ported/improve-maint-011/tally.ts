type Group = { enabled: boolean; members: { id: string }[] };
class Base {
  label = 1;
}
export class Tally extends Base {
  run(groups: Group[], out: Map<string, string>) {
    for (const group of groups) {
      if (group.enabled) {
        for (const member of group.members) {
          if (member.id) {
            out.set(member.id, 'seen');
          }
          out.set('member', member.id);
        }
        out.set('group', 'seen');
      }
      out.set('last', 'seen');
    }
  }
}
