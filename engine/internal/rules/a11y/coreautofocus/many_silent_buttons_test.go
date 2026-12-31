package coreautofocus_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
)

// Reading the file again for each button takes minutes here; reading it once takes about a second.
const manyButtonsLimit = 15 * time.Second

func TestManyButtonsWithoutANameFinishQuickly(t *testing.T) {
	const branches, buttons = 400, 4
	var source strings.Builder
	source.WriteString("export function Bar({ step, onClose, onUndo }: { step: number; onClose: () => void; onUndo: () => void }) {\n")
	for index := range branches {
		fmt.Fprintf(&source, `  if (step === %d) {
    return (
      <div role="toolbar" aria-label="Formatting">
        <button type="button" onClick={onUndo} />
        <button type="button" onClick={onUndo}><img src="/undo.svg" alt="" /></button>
        <button type="button" onClick={onClose}><i className="fa fa-trash" /></button>
        <button type="button" onClick={onClose}><svg viewBox="0 0 16 16" aria-hidden="true"><path d="M2 2l12 12M14 2L2 14" /></svg></button>
        <button type="button" onClick={onClose} aria-label="Close"><i className="fa fa-times" /></button>
        <div className="row" onClick={onClose}>Close</div>
      </div>
    );
  }
`, index)
	}
	source.WriteString("  return null;\n}\n")
	document := jsxPage(source.String())
	start := time.Now()
	found := 0
	for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
		if finding.RuleID() == "a11y-button-missing-name" {
			found++
		}
	}
	taken := time.Since(start)
	t.Logf("%d findings in %s", found, taken)
	if found != branches*buttons {
		t.Errorf("got %d findings, want %d", found, branches*buttons)
	}
	if taken > manyButtonsLimit {
		t.Errorf("took %s, limit %s", taken, manyButtonsLimit)
	}
}
