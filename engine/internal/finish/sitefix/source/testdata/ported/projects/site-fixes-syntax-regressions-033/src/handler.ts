useEffect(() => {
    if (id) {
      fetch(url);
    }
  }, [id]);