package protocol

import (
	"encoding/json"
	"errors"
	"io"
)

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
