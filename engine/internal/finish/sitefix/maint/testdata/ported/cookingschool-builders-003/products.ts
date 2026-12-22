export function attach(rows: string[], images: Map<string, Unresolved>, sink: string[]) {
  for (const sku of rows) {
    const rowImages = images.get(sku);
    if (rowImages && rowImages.length > 0) {
      for (const image of rowImages.slice(0, 4)) {
        if (image) sink.push(image);
      }
    }
  }
}