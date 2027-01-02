package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// StringPairs keeps the planner's fixed pairs while checking external JSON before
// encoding/json can truncate extra values or fill missing and null strings with "".
type StringPairs [][2]string

func (pairs *StringPairs) UnmarshalJSON(data []byte) error {
	var rows [][]*string
	if err := json.Unmarshal(data, &rows); err != nil {
		return err
	}
	if rows == nil {
		*pairs = nil
		return nil
	}
	decoded := make(StringPairs, len(rows))
	for index, row := range rows {
		if len(row) != len(decoded[index]) || row[0] == nil || row[1] == nil {
			return fmt.Errorf("expected exactly two strings in pair at index %d", index)
		}
		decoded[index] = [2]string{*row[0], *row[1]}
	}
	*pairs = decoded
	return nil
}

// DecodeRequest reads exactly one JSON object from a one-shot input or a bounded session frame.
// A terminal may stay open after the user enters the request, so check only its buffered remainder.
func DecodeRequest(input io.Reader, terminal bool) (*Request, error) {
	decoder := json.NewDecoder(input)
	var request *Request
	if err := decoder.Decode(&request); err != nil {
		return nil, err
	}
	if request == nil {
		return nil, errors.New("expected a scan request object")
	}
	if terminal {
		decoder = json.NewDecoder(decoder.Buffered())
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, errors.New("unexpected value after the scan request")
	}
	return request, nil
}
