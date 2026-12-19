// Port of lib/maintainability/types/scan-worker.ts.
package model

// ScanWorkerData is what the scan hands each worker thread when it starts it.
type ScanWorkerData struct {
	Root            string
	JsFiles         []string
	AnalysisOptions AnalysisOptions
}

// BatchRequest is a batch of project-relative files, starting at position `Batch` of the scan's file list.
type BatchRequest struct {
	Batch  int
	Files  []string
	Limits []AnalysisLimits
	// CachedFacts has one entry per file; a nil entry is undefined in TypeScript.
	CachedFacts []*CachedFileFacts
}

// BatchReply is the analyses of one batch, in the order the files were sent.
type BatchReply struct {
	Batch   int
	Results []SourceAnalysis
}
