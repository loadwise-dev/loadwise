//go:build linux || darwin

package replay

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

// readListing lists a directory by name and kind. Stamps are read one by one where a digest needs them, since a
// Unix directory does not hold them.
func readListing(directory string) (*listing, error) {
	// Opening anything but a directory fails at once; a named pipe would otherwise wait for its other end.
	handle, err := os.OpenFile(directory, os.O_RDONLY|unix.O_DIRECTORY, 0)
	if err != nil {
		return nil, err
	}
	defer handle.Close()
	var own unix.Stat_t
	if err := unix.Fstat(int(handle.Fd()), &own); err != nil {
		return nil, err
	}
	entries, err := handle.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	result := &listing{path: directory, nodes: make([]*node, len(entries)), index: make(map[string]*node, len(entries)),
		changedAt: own.Ctim.Nano(), device: uint64(own.Dev)}
	for index, entry := range entries {
		kind := kindFile
		switch mode := entry.Type(); {
		case mode&fs.ModeSymlink != 0:
			kind = kindLink
		case mode.IsDir():
			kind = kindDirectory
		}
		result.nodes[index] = &node{name: entry.Name(), stamp: stamp{kind: kind}}
		result.index[entry.Name()] = result.nodes[index]
	}
	result.sort()
	return result, nil
}

// find is the entry of a listing under a name, nil when the listing has no such name.
func (list *listing) find(name string) (*node, error) {
	return list.index[name], nil
}

// stamp reads the stamp of an entry of the listing, once.
func (list *listing) stamp(entry *node) error {
	list.mutex.Lock()
	defer list.mutex.Unlock()
	if entry.stamped {
		return nil
	}
	read, err := statNode(list.path, entry.name)
	if err != nil {
		return err
	}
	if read == nil {
		// The entry left between the listing and this stat: the directory is changing under the pass.
		return unobservable(list.path+"/"+entry.name, "stat")
	}
	*entry = *read
	return nil
}

// lookup is the entry a directory holds under a name as the operating system resolves it, nil when there is none.
// It does not list the directory: a Unix stat is cheaper than reading a large folder.
func (source *disk) lookup(directory string, name string) (*node, error) {
	return statNode(directory, name)
}

// named is lookup for a pass that only compares: on Unix the same stat.
func (source *disk) named(directory string, name string) (*node, error) {
	return statNode(directory, name)
}

func statNode(directory string, name string) (*node, error) {
	var info unix.Stat_t
	if err := unix.Lstat(directory+"/"+name, &info); err != nil {
		if missingError(err) {
			return nil, nil
		}
		return nil, err
	}
	kind := kindFile
	switch info.Mode & unix.S_IFMT {
	case unix.S_IFLNK:
		kind = kindLink
	case unix.S_IFDIR:
		kind = kindDirectory
	}
	value := stamp{kind: kind, mode: uint32(info.Mode), owner: uint64(info.Uid)<<32 | uint64(info.Gid), id: uint64(info.Ino),
		device: uint64(info.Dev)}
	found := &node{name: name, stamp: value, stamped: true}
	if kind != kindDirectory {
		found.stamp.size = info.Size
		found.stamp.modified = info.Mtim.Nano()
		found.stamp.changed = info.Ctim.Nano()
		found.changedAt = info.Ctim.Nano()
	}
	return found, nil
}

// ownChange is the change time and device of a directory itself.
func (source *disk) ownChange(directory string) (changedAt int64, device uint64, err error) {
	var info unix.Stat_t
	if err := unix.Stat(directory, &info); err != nil {
		return 0, 0, err
	}
	return info.Ctim.Nano(), uint64(info.Dev), nil
}

func missingError(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR)
}
