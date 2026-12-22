interface Packet { when: Date }
export function inspect(packet: Packet) { return packet.when; }
