package fixwrite

import "io"

// ReadUnlinkedFile reads a regular file of at most maximumBytes that has one name and is no link. ok is false for any
// other file. changed is true when another file took its place between the check and the read.
func ReadUnlinkedFile(file string, maximumBytes int64) (contents []byte, ok, changed bool, err error) {
	checked, err := identityOfPath(file)
	if err != nil {
		return nil, false, false, err
	}
	if !checked.regular || checked.links != 1 || checked.size > maximumBytes {
		return nil, false, false, nil
	}
	contents, changed, err = readChecked(file, checked, maximumBytes)
	return contents, err == nil && !changed, changed, err
}

func readChecked(file string, checked fileIdentity, maximumBytes int64) (contents []byte, changed bool, err error) {
	source, err := openNoFollow(file, false)
	if err != nil {
		return nil, false, err
	}
	defer source.Close()
	opened, err := identityOfOpenFile(source)
	if err != nil {
		return nil, false, err
	}
	if !opened.regular || opened.links != 1 || !opened.isSameFile(checked) || opened.size > maximumBytes {
		return nil, true, nil
	}
	// One byte more than the limit shows a file that grew meanwhile.
	contents, err = io.ReadAll(io.LimitReader(source, maximumBytes+1))
	return contents, int64(len(contents)) > maximumBytes, err
}
