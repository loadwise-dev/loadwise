package replay

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The fixed part of FILE_ID_BOTH_DIR_INFO, which one enumeration of a directory returns for every entry. Go's
// os.ReadDir reads the same records but drops the change time and the file id.
const (
	infoNextEntry      = 0
	infoCreationTime   = 8
	infoLastWriteTime  = 24
	infoChangeTime     = 32
	infoEndOfFile      = 40
	infoAttributes     = 56
	infoNameLength     = 60
	infoReparseTag     = 64
	infoShortLength    = 68
	infoShortName      = 70
	infoFileID         = 96
	infoName           = 104
	enumerationBuffer  = 64 << 10
	filetimeEpochTicks = 116444736000000000
	maxPlainPath       = 247
)

// fileBasicInfo is FILE_BASIC_INFO.
type fileBasicInfo struct {
	CreationTime, LastAccessTime, LastWriteTime, ChangeTime int64
	FileAttributes                                          uint32
	_                                                       uint32
}

// fileStandardInfo is FILE_STANDARD_INFO.
type fileStandardInfo struct {
	AllocationSize, EndOfFile int64
	NumberOfLinks             uint32
	DeletePending, Directory  byte
}

// extendedPath lets the Windows calls below take a path longer than MAX_PATH, as the os package does for its own.
func extendedPath(path string) string {
	if len(path) <= maxPlainPath || strings.HasPrefix(path, `\\?\`) {
		return path
	}
	if strings.HasPrefix(path, `\\`) {
		return `\\?\UNC` + path[1:]
	}
	return `\\?\` + path
}

func openDirectory(directory string) (windows.Handle, error) {
	name, err := windows.UTF16PtrFromString(extendedPath(directory))
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(name, windows.FILE_LIST_DIRECTORY,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

// readListing enumerates a directory once, which yields the stamp of every entry.
func readListing(directory string) (*listing, error) {
	handle, err := openDirectory(directory)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: directory, Err: err}
	}
	defer windows.CloseHandle(handle)
	var own fileBasicInfo
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&own)),
		uint32(unsafe.Sizeof(own))); err != nil {
		return nil, &fs.PathError{Op: "stat", Path: directory, Err: err}
	}
	result := &listing{path: directory, index: map[string]*node{}, changedAt: unixNanoseconds(own.ChangeTime)}
	buffer := make([]byte, enumerationBuffer)
	class := uint32(windows.FileIdBothDirectoryRestartInfo)
	for {
		err := windows.GetFileInformationByHandleEx(handle, class, &buffer[0], uint32(len(buffer)))
		if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
			break
		}
		if err != nil {
			return nil, &fs.PathError{Op: "readdir", Path: directory, Err: err}
		}
		class = windows.FileIdBothDirectoryInfo
		for record := buffer; ; {
			if entry := entryOf(record); entry != nil {
				result.nodes = append(result.nodes, entry)
				result.index[strings.ToLower(entry.name)] = entry
				result.foreign = result.foreign || !ascii(entry.name)
			}
			next := binary.LittleEndian.Uint32(record[infoNextEntry:])
			if next == 0 {
				break
			}
			record = record[next:]
		}
	}
	result.sort()
	return result, nil
}

func utf16Text(encoded []byte) string {
	units := make([]uint16, len(encoded)/2)
	for index := range units {
		units[index] = binary.LittleEndian.Uint16(encoded[2*index:])
	}
	return string(utf16.Decode(units))
}

// entryOf is the entry of one enumeration record, nil for the directory's own "." and "..".
func entryOf(record []byte) *node {
	name := utf16Text(record[infoName : infoName+int(binary.LittleEndian.Uint32(record[infoNameLength:]))])
	if name == "." || name == ".." {
		return nil
	}
	attributes := binary.LittleEndian.Uint32(record[infoAttributes:])
	var tag uint32
	if attributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		tag = binary.LittleEndian.Uint32(record[infoReparseTag:])
	}
	identity := binary.LittleEndian.Uint64(record[infoFileID:])
	entry := &node{name: name, alias: utf16Text(record[infoShortName : infoShortName+int(record[infoShortLength])]), stamped: true}
	switch {
	case tag == windows.IO_REPARSE_TAG_SYMLINK || tag == windows.IO_REPARSE_TAG_MOUNT_POINT:
		entry.stamp.kind = kindLink
	case attributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0:
		// Any other reparse point, such as a cloud placeholder, is the folder or file it looks like; its tag is stamped.
		entry.stamp = stamp{kind: kindDirectory, mode: attributes & (windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT),
			owner: uint64(tag), id: identity}
		return entry
	default:
		entry.stamp.kind = kindFile
		// What the directory says about a file is only a first answer (stamp).
		entry.stamped = false
	}
	changed := int64(binary.LittleEndian.Uint64(record[infoChangeTime:]))
	entry.stamp.mode = attributes
	entry.stamp.owner = uint64(tag)
	entry.stamp.size = int64(binary.LittleEndian.Uint64(record[infoEndOfFile:]))
	entry.stamp.modified = int64(binary.LittleEndian.Uint64(record[infoLastWriteTime:]))
	entry.stamp.changed = changed
	entry.stamp.born = int64(binary.LittleEndian.Uint64(record[infoCreationTime:]))
	entry.stamp.id = identity
	entry.changedAt = unixNanoseconds(changed)
	return entry
}

// unixNanoseconds converts a FILETIME; zero stays zero, the mark of a file system without change times.
func unixNanoseconds(ticks int64) int64 {
	if ticks == 0 {
		return 0
	}
	return (ticks - filetimeEpochTicks) * 100
}

// deviceNames are the names Windows resolves to a device in any directory, whatever follows the first dot.
var deviceNames = []string{"CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$",
	"COM0", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
	"LPT0", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9"}

func ascii(name string) bool {
	for index := 0; index < len(name); index++ {
		if name[index] >= 0x80 {
			return false
		}
	}
	return true
}

// plainName reports whether Windows can find the name only as an entry spelled that way, in either case, or as a
// short name: ASCII without wildcard, stream or control characters, and no device.
func plainName(name string) bool {
	if name == "" || !ascii(name) {
		return false
	}
	for index := 0; index < len(name); index++ {
		if name[index] < 0x20 || strings.IndexByte(`*?"<>|\/:`, name[index]) >= 0 {
			return false
		}
	}
	stem, _, _ := strings.Cut(name, ".")
	return !slices.Contains(deviceNames, strings.ToUpper(strings.TrimRight(stem, " ")))
}

// find is the entry of a listing under a name as Windows matches names: without regard to case or to trailing dots
// and spaces, and also by short name. It is nil when the listing has no such entry.
//
// A colon asks for a stream of the entry before it, which is how Windows reads a module name such as node:fs.
// Nothing is there as long as that entry is missing; a stream of an entry that exists is not followed.
func (list *listing) find(name string) (*node, error) {
	name = strings.TrimRight(name, ". ")
	if holder, _, stream := strings.Cut(name, ":"); stream {
		if held, err := list.find(holder); held != nil || err != nil {
			return nil, unobservable(list.path+`\`+name, "stream")
		}
		return nil, nil
	}
	if name == "" {
		return nil, unobservable(list.path+`\`+name, "name")
	}
	if found := list.index[strings.ToLower(name)]; found != nil {
		return found, nil
	}
	for _, candidate := range list.nodes {
		if strings.EqualFold(candidate.name, name) || (candidate.alias != "" && strings.EqualFold(candidate.alias, name)) {
			return candidate, nil
		}
	}
	return nil, nil
}

// absent reports whether the operating system finds nothing under the name. Any other failure is not absence.
func absent(directory string, name string) (bool, error) {
	_, err := os.Lstat(filepath.Join(directory, name))
	if err == nil {
		return false, nil
	}
	if missingError(err) {
		return true, nil
	}
	return false, err
}

// lookup is the entry a directory holds under a name as the operating system resolves it, nil when there is none.
// A name the system finds but the listing does not match cannot be followed by stamps.
func (source *disk) lookup(directory string, name string) (*node, error) {
	list, err := source.list(directory)
	if err != nil {
		return nil, err
	}
	found, err := list.find(name)
	if err != nil {
		return nil, err
	}
	if found != nil {
		return found, list.stamp(found)
	}
	// Asking Windows about every name a check looked up in vain would cost more than reading the folders: it is
	// asked only where it could find what the listing does not show.
	if holder, _, _ := strings.Cut(strings.TrimRight(name, ". "), ":"); !list.foreign && plainName(holder) {
		return nil, nil
	}
	gone, err := absent(directory, name)
	if err != nil {
		return nil, err
	}
	if !gone {
		return nil, unobservable(directory+`\`+name, "listing")
	}
	return nil, nil
}

// ownChange is the change time of a directory itself. Windows volumes are told apart by path (trustedVolume).
func (source *disk) ownChange(directory string) (changedAt int64, device uint64, err error) {
	list, err := source.list(directory)
	if err != nil {
		return 0, 0, err
	}
	return list.changedAt, 0, nil
}

// missingError is a failure that means no entry has the name: it does not exist, or Windows refuses the name itself.
func missingError(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	var code windows.Errno
	return errors.As(err, &code) && (code == windows.ERROR_INVALID_NAME || code == windows.ERROR_DIRECTORY || code == windows.ERROR_BAD_PATHNAME)
}

// named is lookup for a pass that only compares: an entry the listing does not match counts as gone.
func (source *disk) named(directory string, name string) (*node, error) {
	list, err := source.list(directory)
	if err != nil {
		return nil, err
	}
	found, err := list.find(name)
	if found == nil || err != nil {
		return nil, err
	}
	return found, list.stamp(found)
}

// stamp replaces what the directory says about a file by what the file itself says, once. NTFS brings a directory
// entry up to date when the handle that changed the file is closed, and only the entry of the name that handle was
// opened by: a file its writer still holds open, or one changed through another hard link, keeps the size and the
// times of its old content in the listing. The identity stays the listing's: it belongs to the name.
func (list *listing) stamp(entry *node) error {
	list.mutex.Lock()
	defer list.mutex.Unlock()
	if entry.stamped {
		return nil
	}
	path := filepath.Join(list.path, entry.name)
	basic, standard, err := fileInformation(path)
	if err != nil {
		// The file left or was replaced since the listing: the directory is changing under the pass.
		return unobservable(path, "stat")
	}
	entry.stamp.mode = basic.FileAttributes
	entry.stamp.size = standard.EndOfFile
	entry.stamp.modified = basic.LastWriteTime
	entry.stamp.changed = basic.ChangeTime
	entry.stamp.born = basic.CreationTime
	entry.changedAt = unixNanoseconds(basic.ChangeTime)
	entry.stamped = true
	return nil
}

// verbatimPath has Windows take a path as it is spelled: a file named like a device, or with a dot at its end, is
// then that file. The paths given are absolute and clean.
func verbatimPath(path string) string {
	if strings.HasPrefix(path, `\\?\`) {
		return path
	}
	if strings.HasPrefix(path, `\\`) {
		return `\\?\UNC` + path[1:]
	}
	return `\\?\` + path
}

// fileInformation asks a file for its times, attributes and size. It opens the file for nothing but that, which no
// other program's hold on the file refuses, and opens a placeholder itself rather than what it stands for.
func fileInformation(path string) (basic fileBasicInfo, standard fileStandardInfo, err error) {
	name, err := windows.UTF16PtrFromString(verbatimPath(path))
	if err != nil {
		return basic, standard, err
	}
	handle, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return basic, standard, err
	}
	defer windows.CloseHandle(handle)
	if err := windows.GetFileInformationByHandleEx(handle, windows.FileBasicInfo, (*byte)(unsafe.Pointer(&basic)),
		uint32(unsafe.Sizeof(basic))); err != nil {
		return basic, standard, err
	}
	err = windows.GetFileInformationByHandleEx(handle, windows.FileStandardInfo, (*byte)(unsafe.Pointer(&standard)),
		uint32(unsafe.Sizeof(standard)))
	return basic, standard, err
}
