package privatedir

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	// usersMayWrite is what a folder inherits in a profile that grants another group the right to modify it.
	usersMayWrite = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;OW)(A;OICI;0x1301bf;;;BU)"
	// usersMayRead grants the same group only what does not change anything.
	usersMayRead = "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;OW)(A;OICI;0x1200a9;;;BU)"
)

func userAccount(t *testing.T) string {
	t.Helper()
	known := trusted()
	if known.err != nil {
		t.Fatal(known.err)
	}
	return known.user.String()
}

// folderWith makes a folder with the given rights, where OW stands for the user.
func folderWith(t *testing.T, path string, rights string) {
	t.Helper()
	descriptor, err := windows.SecurityDescriptorFromString(strings.ReplaceAll(rights, ";OW)", ";"+userAccount(t)+")"))
	if err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attributes := &windows.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(*attributes))
	if err := windows.CreateDirectory(name, attributes); err != nil {
		t.Fatal(err)
	}
}

func rightsOf(t *testing.T, path string) string {
	t.Helper()
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatal(err)
	}
	return descriptor.String()
}

func mustOpen(t *testing.T, directory string) *Folder {
	t.Helper()
	folder, err := Open(directory)
	if err != nil {
		t.Fatalf("Open(%s): %v", directory, err)
	}
	t.Cleanup(folder.Close)
	return folder
}

func sameFolder(t *testing.T, left string, right string) bool {
	t.Helper()
	first, err := os.Stat(left)
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.Stat(right)
	if err != nil {
		t.Fatal(err)
	}
	return os.SameFile(first, second)
}

func TestANewFolderAndWhatIsMadeInItAreClosedToOtherAccounts(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "loadwise", "cache")
	folder := mustOpen(t, directory)
	if !sameFolder(t, folder.Path, directory) {
		t.Fatalf("the folder is %s, want %s", folder.Path, directory)
	}
	if strings.HasPrefix(folder.Path, `\\?\`) {
		t.Errorf("the path %s cannot be joined with a slash", folder.Path)
	}
	// Windows writes some accounts by an alias, such as LA for the built-in administrator; both sides go through it.
	closed, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + userAccount(t) + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		t.Fatal(err)
	}
	want := closed.String()
	if rights := rightsOf(t, directory); !strings.HasSuffix(rights, want) {
		t.Errorf("the folder's rights are %s, want %s", rights, want)
	}
	// wazero joins its file names to the folder with a forward slash.
	file, err := os.Create(folder.Path + "/entry")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if !PrivateHandle(windows.Handle(file.Fd())) {
		t.Errorf("a file made in the folder is not private: %s", rightsOf(t, file.Name()))
	}
}

func TestAnExistingFolderOnlyTrustedAccountsCanWriteIsKept(t *testing.T) {
	// An ordinary profile: the folder was made by an earlier version and inherited the profile's rights.
	profile := filepath.Join(t.TempDir(), "profile")
	folderWith(t, profile, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;OW)")
	for name, rights := range map[string]string{"inherited": "", "others may read": usersMayRead} {
		directory := filepath.Join(profile, strings.ReplaceAll(name, " ", "-"))
		if rights == "" {
			if err := os.Mkdir(directory, 0o755); err != nil {
				t.Fatal(err)
			}
		} else {
			folderWith(t, directory, rights)
		}
		kept := filepath.Join(directory, "kept")
		if err := os.WriteFile(kept, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		folder := mustOpen(t, directory)
		if _, err := os.Stat(filepath.Join(folder.Path, "kept")); err != nil {
			t.Errorf("%s: the existing folder is not the one used: %v", name, err)
		}
	}
}

func TestAFolderAnotherAccountCanWriteIsLeftForOneBesideIt(t *testing.T) {
	base := t.TempDir()
	directory := filepath.Join(base, "cache")
	folderWith(t, directory, usersMayWrite)
	planted := filepath.Join(directory, "planted")
	if err := os.WriteFile(planted, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := rightsOf(t, directory)
	folder := mustOpen(t, directory)
	beside := directory + "." + userAccount(t)
	if !sameFolder(t, folder.Path, beside) {
		t.Fatalf("the folder is %s, want %s", folder.Path, beside)
	}
	if !PrivateHandle(folder.held) {
		t.Error("the folder beside it is not private")
	}
	if rightsOf(t, directory) != before {
		t.Error("the rights of the folder that was there were changed")
	}
	if listed, err := os.ReadDir(directory); err != nil || len(listed) != 1 {
		t.Errorf("the folder that was there now holds %v (%v)", listed, err)
	}
	// The next run finds the same folder again.
	folder.Close()
	if again := mustOpen(t, directory); again.Path != folder.Path {
		t.Errorf("the second run uses %s, the first used %s", again.Path, folder.Path)
	}
}

func TestNoFolderIsUsedWhenTheOneBesideItIsNotPrivateEither(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "cache")
	folderWith(t, directory, usersMayWrite)
	folderWith(t, directory+"."+userAccount(t), usersMayWrite)
	if folder, err := Open(directory); err == nil {
		folder.Close()
		t.Fatalf("a folder others can write is used: %s", folder.Path)
	}
}

func TestAFileOrALinkInTheFoldersPlaceIsNotFollowed(t *testing.T) {
	base := t.TempDir()
	target := mustOpen(t, filepath.Join(base, "target"))
	asFile := filepath.Join(base, "file")
	if err := os.WriteFile(asFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	asLink := filepath.Join(base, "link")
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", asLink, target.Path).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %v: %s", err, output)
	}
	for _, directory := range []string{asFile, asLink} {
		folder := mustOpen(t, directory)
		if !sameFolder(t, folder.Path, directory+"."+userAccount(t)) {
			t.Errorf("%s: the folder used is %s", directory, folder.Path)
		}
	}
	if listed, err := os.ReadDir(target.Path); err != nil || len(listed) != 0 {
		t.Errorf("the folder the link leads to holds %v (%v)", listed, err)
	}
}

// Between the check of a folder and the use of what it holds, nothing on its path can be exchanged: Windows
// refuses to rename or remove a folder that is held open, and every folder above it.
func TestAHeldFolderCannotBeExchanged(t *testing.T) {
	base := t.TempDir()
	above := filepath.Join(base, "above")
	directory := filepath.Join(above, "loadwise", "cache")
	folder, err := Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	moves := map[string]string{directory: directory + "-moved", filepath.Dir(directory): filepath.Dir(directory) + "-moved", above: above + "-moved"}
	for from, to := range moves {
		if err := os.Rename(from, to); err == nil {
			t.Errorf("%s was renamed while the folder was held", from)
		}
		if err := renameInPlace(from, to); err == nil {
			t.Errorf("%s was renamed in place while the folder was held", from)
		}
	}
	if err := os.Remove(directory); err == nil {
		t.Error("the folder was removed while it was held")
	}
	if err := os.WriteFile(filepath.Join(folder.Path, "entry"), nil, 0o600); err != nil {
		t.Errorf("a held folder cannot be written in: %v", err)
	}
	folder.Close()
	if err := renameInPlace(directory, directory+"-moved"); err != nil {
		t.Errorf("the folder is still held after Close: %v", err)
	}
	if err := os.Rename(above, above+"-moved"); err != nil {
		t.Errorf("a folder above is still held after Close: %v", err)
	}
}

// renameInPlace renames as POSIX does, which Windows allows for a file that is open elsewhere.
func renameInPlace(from string, to string) error {
	const posixSemantics, fileRenameInfoEx = 0x2, 22
	name, err := windows.UTF16PtrFromString(from)
	if err != nil {
		return err
	}
	handle, err := windows.CreateFile(name, windows.DELETE|windows.SYNCHRONIZE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	target, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	// FILE_RENAME_INFO: the flags, the root folder's handle, the length of the name in bytes, the name.
	var header struct {
		flags  uint32
		root   windows.Handle
		length uint32
	}
	nameOffset := unsafe.Offsetof(header.length) + unsafe.Sizeof(header.length)
	request := make([]byte, int(nameOffset)+2*len(target))
	info := (*struct {
		flags  uint32
		root   windows.Handle
		length uint32
	})(unsafe.Pointer(&request[0]))
	info.flags, info.length = posixSemantics, uint32(2*(len(target)-1))
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&request[nameOffset])), len(target)), target)
	return windows.SetFileInformationByHandle(handle, fileRenameInfoEx, &request[0], uint32(len(request)))
}

func TestARelativeFolderIsRefused(t *testing.T) {
	if folder, err := Open(filepath.Join("cache", "loadwise")); err == nil {
		folder.Close()
		t.Fatal("a relative folder was opened")
	}
}

func TestOnlyTrustedOwnersAndWritersMakeAFolderPrivate(t *testing.T) {
	user := userAccount(t)
	cases := map[string]struct {
		rights  string
		private bool
	}{
		"the user's, for the user alone":        {"O:" + user + "D:P(A;OICI;FA;;;" + user + ")", true},
		"the administrators', made elevated":    {"O:BAD:P(A;OICI;FA;;;" + user + ")(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)", true},
		"the system's":                          {"O:SYD:P(A;;FA;;;SY)", true},
		"others may read":                       {"O:" + user + "D:(A;;FA;;;" + user + ")(A;OICI;FR;;;WD)(A;;0x1200a9;;;BU)", true},
		"a write right others are denied":       {"O:" + user + "D:(D;;FA;;;WD)(A;;FA;;;" + user + ")", true},
		"another account owns it":               {"O:BUD:P(A;OICI;FA;;;" + user + ")", false},
		"no owner":                              {"D:P(A;OICI;FA;;;" + user + ")", false},
		"no access list":                        {"O:" + user, false},
		"an access list open to all":            {"O:" + user + "D:NO_ACCESS_CONTROL", false},
		"everyone may write":                    {"O:" + user + "D:(A;;FA;;;" + user + ")(A;;FA;;;WD)", false},
		"a group may modify":                    {"O:" + user + "D:(A;;FA;;;" + user + ")(A;OICI;0x1301bf;;;BU)", false},
		"a group may add files":                 {"O:" + user + "D:(A;;FA;;;" + user + ")(A;;0x2;;;AU)", false},
		"a group may remove what it holds":      {"O:" + user + "D:(A;;FA;;;" + user + ")(A;;0x40;;;AU)", false},
		"a group may change the rights":         {"O:" + user + "D:(A;;FA;;;" + user + ")(A;;WD;;;AU)", false},
		"a group may write what is made in it":  {"O:" + user + "D:(A;;FA;;;" + user + ")(A;OICIIO;GA;;;AU)", false},
		"whoever makes a file may write it":     {"O:" + user + "D:(A;;FA;;;" + user + ")(A;OICIIO;GA;;;CO)", false},
		"a right that depends on a condition":   {"O:" + user + "D:(A;;FA;;;" + user + ")(XA;;FA;;;WD;(Member_of{SID(BA)}))", false},
		"a right to one property of the object": {"O:" + user + "D:(A;;FA;;;" + user + ")(OA;;WP;bf967aba-0de6-11d0-a285-00aa003049e2;;WD)", false},
	}
	for name, sample := range cases {
		descriptor, err := windows.SecurityDescriptorFromString(sample.rights)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := privateDescriptor(descriptor, trusted()); got != sample.private {
			t.Errorf("%s (%s): private %v, want %v", name, sample.rights, got, sample.private)
		}
	}
}
