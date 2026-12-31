package editorserver

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/machine"
)

// jsonMarshal encodes as JSON.stringify does: <, > and & stay as they are.
func jsonMarshal(value any) ([]byte, error) {
	var output bytes.Buffer
	encoder := json.NewEncoder(&output)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(output.Bytes(), []byte("\n")), nil
}

func jsonNumber(value int) string { return strconv.Itoa(value) }

func panicText(panicked any) string { return fmt.Sprint(panicked) }

func totalMemory() uint64 { return machine.TotalMemory() }
