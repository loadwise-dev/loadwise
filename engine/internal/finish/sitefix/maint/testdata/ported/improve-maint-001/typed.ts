export class Drawing {
  private line(a: number, b: number, c: number, d?: number, e?: number, scale = 2) {
    return [a, b, c, d, e, scale];
  }
  render() { return [this.line(1, 2, 3, undefined), this.line(2, 3, 4, 5, 6, 7)]; }
}
