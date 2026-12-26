useEffect(() => {
  void (async () => {
    try {
      try {
        await fetch('/api');
      } catch (err) {
        throw new Error('request failed', { cause: err });
      }
    } catch (err) {
      if (err.name !== 'AbortError') throw err;
    }
  })();
}, []);
