//go:build !linux && !darwin && !windows

package replay

import "errors"

// Replay knows how to stamp files on Linux, macOS and Windows only; elsewhere no volume is trusted, so nothing is
// stored and nothing is replayed.

var errUnsupported = errors.New("replay: unsupported system")

func readListing(string) (*listing, error) { return nil, errUnsupported }

func (list *listing) find(string) (*node, error) { return nil, errUnsupported }

func (list *listing) stamp(*node) error { return errUnsupported }

func (source *disk) lookup(string, string) (*node, error) { return nil, errUnsupported }

func (source *disk) named(string, string) (*node, error) { return nil, errUnsupported }

func (source *disk) ownChange(string) (int64, uint64, error) { return 0, 0, errUnsupported }

func missingError(error) bool { return false }

func volumeKey(string, uint64) string { return "" }

func trustedVolume(string) bool { return false }
