const declarationFile = /\.d\.[cm]?ts$/i;

function isSourceInput(filename: string): boolean {
  return /\.[cm]?[jt]sx?$/i.test(filename) && !declarationFile.test(filename);
}

export { declarationFile, isSourceInput };
