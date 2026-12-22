class Guard {
  run() { return () => repo.findOneBy({ id }); }
}
