package checkrun

// OpenInBrowser opens an address with the program that also opens the HTML report.
func OpenInBrowser(url string) error { return openBrowserFunc(url) }
