import { Shape } from './b';
import { Base } from './c';

export function area(shape: Shape): number {
  return shape.size;
}
export class Square extends Base {}
