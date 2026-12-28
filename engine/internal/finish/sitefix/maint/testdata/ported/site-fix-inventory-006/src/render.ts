export class Drawing {
  private line(left: number, top: number, right: number, bottom: number, width: number, scale: number) {
    return [left, top, right, bottom, width, scale];
  }
  render() { return this.line(1, 2, 3, 4, 5, 6); }
}