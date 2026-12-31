package fixwrite

// Bounded reads of the files a fix looks at.

import (
	"errors"
	"io"
	iofs "io/fs"
	"os"
	"unicode/utf8"
)

// UsageError is a refusal the user can act on (CliUsageError); it is never reported as a crash.
type UsageError string

func (message UsageError) Error() string { return string(message) }

// InvalidTextError says a fix target is not UTF-8. A run skips that file, never writes it and fixes the others.
type InvalidTextError struct{ File string }

func (invalid *InvalidTextError) Error() string {
	return "Invalid UTF-8 in fix target: " + invalid.File + ". Save the file as UTF-8 before applying fixes."
}

// ReadText reads a fix target. Bytes are checked before use: a replaced character cannot be recovered on write.
func ReadText(file string) (string, error) {
	contents, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(contents) {
		return "", &InvalidTextError{file}
	}
	return string(contents), nil
}

// ReadBoundedText reads a regular file of at most maximumBytes; false for a larger one, one that grew meanwhile and
// one that is not UTF-8.
func ReadBoundedText(path string, maximumBytes int64) (string, bool, error) {
	file, err := openForRead(path)
	if err != nil {
		return "", false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", false, err
	}
	if !info.Mode().IsRegular() || info.Size() > maximumBytes {
		return "", false, nil
	}
	// One byte more than the observed size detects growth.
	contents, err := io.ReadAll(io.LimitReader(file, info.Size()+1))
	if err != nil {
		return "", false, err
	}
	if int64(len(contents)) > info.Size() || !utf8.Valid(contents) {
		return "", false, nil
	}
	return string(contents), true, nil
}

// CurrentText is the text of a file, or nil when there is none.
func CurrentText(file string) (*string, error) {
	text, err := ReadText(file)
	if errors.Is(err, iofs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &text, nil
}
