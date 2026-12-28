useEffect(() => {
  try {
    void (async () => {
      await fetch('/api');
    })();
  } catch (err) {
    if (err.name !== 'AbortError') report(err);
  }
}, []);
