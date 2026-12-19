// Port of lib/maintainability/analysis/exercise-snapshot.ts.
package analysismodule

import (
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

const maxExerciseFiles = 5000

var variantPattern = jsre.MustCompile(`^([\w-]+)_([1-9]\d{0,2})(_correct)?\.[cm]?[jt]sx?$`, "")

// exerciseVariant is what manifestFor returns for a variant file.
type exerciseVariant struct {
	directory string
	manifest  string
	id        int
}

// manifestFor returns ok=false for undefined.
func manifestFor(file string) (exerciseVariant, bool) {
	match := variantPattern.Exec(posixBasename(file))
	if match == nil {
		return exerciseVariant{}, false
	}
	directory := posixDirname(file)
	stem, _ := match.Group(1)
	identifier, _ := match.Group(2)
	id, _ := strconv.Atoi(identifier)
	return exerciseVariant{directory: directory, manifest: posixJoin(directory, stem+".info.yml"), id: id}, true
}

func mayContainExercises(inventory []string) bool {
	if len(inventory) > maxExerciseFiles {
		return false
	}
	hasManifest := false
	for _, file := range inventory {
		if strings.HasSuffix(file, ".info.yml") {
			hasManifest = true
			break
		}
	}
	if !hasManifest {
		return false
	}
	known := jskit.NewSet(inventory...)
	for _, file := range inventory {
		if variant, isVariant := manifestFor(file); isVariant && known.Has(variant.manifest) {
			return true
		}
	}
	return false
}

// stamp: the TS joins device, inode, size, mtime and ctime in nanoseconds. The virtual file system does not expose
// the device, the inode or the change time, so the stamp is the size and the modification time in nanoseconds.
// ok is false for undefined.
func stamp(fileSystem vfs.FS, file string) (string, bool) {
	info := fileSystem.Stat(file)
	if info == nil || !info.Mode().IsRegular() {
		return "", false
	}
	return strconv.FormatInt(info.Size(), 10) + ":" + strconv.FormatInt(info.ModTime().UnixNano(), 10), true
}

func stillMatchesInventory(fileSystem vfs.FS, root string, inventory []string) bool {
	skippedFiles := []model.SkippedFile{}
	coverage := &system.InventoryCoverage{SkippedLink: false, SkippedFiles: &skippedFiles}
	current, err := system.ListFiles(fileSystem, root, []string{}, nil, nil, coverage)
	if err != nil {
		return false
	}
	if coverage.SkippedLink || len(skippedFiles) > 0 || len(current) != len(inventory) {
		return false
	}
	for index, file := range current {
		if file != inventory[index] {
			return false
		}
	}
	return true
}

// exerciseSnapshot returns nil (undefined in TypeScript) when the scope is incomplete or no capture was possible.
func exerciseSnapshot(fileSystem vfs.FS, root string, inventory []string, completeScope bool) func() bool {
	if !completeScope || !mayContainExercises(inventory) {
		return nil
	}
	canonical := fileSystem.Realpath(root)
	files := make([]string, len(inventory))
	stamps := make([]string, len(inventory))
	for index, file := range inventory {
		files[index] = platformJoin(canonical, file)
		fileStamp, stamped := stamp(fileSystem, files[index])
		if !stamped {
			return nil
		}
		stamps[index] = fileStamp
	}
	// A best-effort stability check for this optional proof, not a filesystem transaction.
	return func() bool {
		if fileSystem.Realpath(root) != canonical || !stillMatchesInventory(fileSystem, root, inventory) {
			return false
		}
		for index, file := range files {
			if current, stamped := stamp(fileSystem, file); !stamped || current != stamps[index] {
				return false
			}
		}
		return true
	}
}
