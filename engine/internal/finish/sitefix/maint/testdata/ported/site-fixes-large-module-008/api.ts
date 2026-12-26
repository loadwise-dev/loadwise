interface Packet {
  when: Date;
  field0: Array<string | null>;
  field1: Array<string | null>;
  field2: Array<string | null>;
  field3: Array<string | null>;
  field4: Array<string | null>;
  field5: Array<string | null>;
  field6: Array<string | null>;
  field7: Array<string | null>;
  field8: Array<string | null>;
  field9: Array<string | null>;
  field10: Array<string | null>;
  field11: Array<string | null>;
  field12: Array<string | null>;
  field13: Array<string | null>;
  field14: Array<string | null>;
  field15: Array<string | null>;
  field16: Array<string | null>;
  field17: Array<string | null>;
  field18: Array<string | null>;
  field19: Array<string | null>;
}
export function inspect(packet: Packet) { return packet.when; }
declare global { interface Window { current: Packet } }