package privatedir

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

// deleteChild is FILE_DELETE_CHILD: the right to remove or rename what a folder holds.
const deleteChild = 0x40

// changeRights are the rights with which an account can change a file or folder, what a folder holds, or who may
// do either.
const changeRights = windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_EA | deleteChild |
	windows.FILE_WRITE_ATTRIBUTES | windows.DELETE | windows.WRITE_DAC | windows.WRITE_OWNER |
	windows.GENERIC_WRITE | windows.GENERIC_ALL

// hold keeps the folder open. While it is, Windows refuses to rename or remove the folder and every folder above
// it, so that the path keeps leading to the folder that was checked.
type hold = windows.Handle

// accounts are the ones that may own a private folder and write in it: the user the process runs as, and the
// system and the administrators, who can take any file anyway. What an elevated process creates belongs to the
// administrators.
type accounts struct {
	user *windows.SID
	err  error
}

var trusted = sync.OnceValue(func() accounts {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return accounts{err: err}
	}
	return accounts{user: user.User.Sid}
})

func (known accounts) include(account *windows.SID) bool {
	return windows.EqualSid(account, known.user) || account.IsWellKnown(windows.WinLocalSystemSid) ||
		account.IsWellKnown(windows.WinBuiltinAdministratorsSid)
}

// Open returns the private folder to use for directory, holding it open until Close. That is directory itself,
// made private if it is missing. Where it exists and is not private (it inherited another account's rights from
// the folder above, another account made it first, or it is a link), the folder is one beside it named for the
// user's account. No existing folder's rights are changed.
func Open(directory string) (*Folder, error) {
	known := trusted()
	if known.err != nil {
		return nil, known.err
	}
	if !filepath.IsAbs(directory) {
		return nil, errRelative
	}
	directory = filepath.Clean(directory)
	// The folders above get the rights they inherit; only the private one is made closed.
	if err := os.MkdirAll(filepath.Dir(directory), 0o700); err != nil {
		return nil, err
	}
	folder, err := openPrivate(directory, known)
	if err != nil {
		folder, err = openPrivate(directory+"."+known.user.String(), known)
	}
	return folder, err
}

// openPrivate makes the folder for the trusted accounts alone, or opens the one that is there if it is private.
func openPrivate(path string, known accounts) (*Folder, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// The rights are set as the folder is made: one made first and closed afterwards could be written in between.
	rights, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + known.user.String() + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return nil, err
	}
	attributes := &windows.SecurityAttributes{SecurityDescriptor: rights}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	if err := windows.CreateDirectory(name, attributes); err != nil && err != windows.ERROR_ALREADY_EXISTS {
		return nil, err
	}
	// Opened for reading without sharing deletion, which is what makes Windows refuse renames while it is open.
	handle, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	real, err := privateFolder(handle)
	if err != nil {
		windows.CloseHandle(handle)
		return nil, err
	}
	return &Folder{Path: real, held: handle}, nil
}

// privateFolder is the real path of an open folder that is private and not a link.
func privateFolder(handle windows.Handle) (string, error) {
	var information windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &information); err != nil {
		return "", err
	}
	const kinds = windows.FILE_ATTRIBUTE_DIRECTORY | windows.FILE_ATTRIBUTE_REPARSE_POINT
	if information.FileAttributes&kinds != windows.FILE_ATTRIBUTE_DIRECTORY || !PrivateHandle(handle) {
		return "", errNotPrivate
	}
	return finalPath(handle)
}

// PrivateHandle reports whether the open file or folder belongs to a trusted account and no other account can
// change it. Asked of the handle, the answer is about the very file that is then read.
func PrivateHandle(handle windows.Handle) bool {
	known := trusted()
	if known.err != nil {
		return false
	}
	descriptor, err := windows.GetSecurityInfo(handle, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	return err == nil && privateDescriptor(descriptor, known)
}

// privateDescriptor reads the owner and the access list. A missing list lets everyone in, and an entry of a kind
// this does not know (conditional, for one property) counts as granting.
func privateDescriptor(descriptor *windows.SECURITY_DESCRIPTOR, known accounts) bool {
	owner, _, err := descriptor.Owner()
	if err != nil || owner == nil || !known.include(owner) {
		return false
	}
	list, _, err := descriptor.DACL()
	if err != nil || list == nil {
		return false
	}
	for index := range uint32(list.AceCount) {
		var entry *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(list, index, &entry) != nil {
			return false
		}
		switch entry.Header.AceType {
		case windows.ACCESS_DENIED_ACE_TYPE:
		case windows.ACCESS_ALLOWED_ACE_TYPE:
			// An entry that only passes down to what the folder holds counts as well: files made there get it.
			account := (*windows.SID)(unsafe.Pointer(&entry.SidStart))
			if entry.Mask&changeRights != 0 && !known.include(account) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// finalPath is the path Windows itself gives for an open folder: no link, no short name, no substituted drive.
func finalPath(handle windows.Handle) (string, error) {
	buffer := make([]uint16, windows.MAX_PATH)
	for {
		length, err := windows.GetFinalPathNameByHandle(handle, &buffer[0], uint32(len(buffer)), 0)
		if err != nil {
			return "", err
		}
		if int(length) < len(buffer) {
			return plainPath(windows.UTF16ToString(buffer[:length])), nil
		}
		buffer = make([]uint16, length+1)
	}
}

// plainPath drops the prefix Windows puts before a final path, which stops forward slashes from separating names:
// wazero joins the names of its cache files with one.
func plainPath(path string) string {
	if share, found := strings.CutPrefix(path, `\\?\UNC\`); found {
		return `\\` + share
	}
	return strings.TrimPrefix(path, `\\?\`)
}

// Close lets go of the folder.
func (folder *Folder) Close() {
	if folder != nil {
		windows.CloseHandle(folder.held)
	}
}
