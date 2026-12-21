export function run() {
  try {
    build();
  } finally {
    done();
    return;
  }
}
