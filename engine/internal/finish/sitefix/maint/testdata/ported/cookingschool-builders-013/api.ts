import { Injectable } from '@nestjs/common';
import { helper } from './helper';

const first = 1;
const second = 2;
const third = 3;
const fourth = 4;
interface Packet {
  field0: string;
  field1: string;
  field2: string;
  field3: string;
  field4: string;
  field5: string;
  field6: string;
  field7: string;
  field8: string;
  field9: string;
  field10: string;
  field11: string;
  field12: string;
  field13: string;
  field14: string;
  field15: string;
  field16: string;
  field17: string;
  field18: string;
  field19: string;
  field20: string;
}

export function inspect(packet: Packet) { return helper(packet.field0); }
