package depslock

import (
	"errors"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

var publicCargoSources = map[string]bool{
	"registry+https://github.com/rust-lang/crates.io-index": true,
	"registry+https://index.crates.io/":                     true,
	"sparse+https://index.crates.io/":                       true,
}

var (
	cargoReplace = pattern(`^(?:replace|"replace"|'replace')\s*=`)
	cargoField   = pattern(`^(name|version|source)\s*=\s*"([^"]+)"\s*(?:#.*)?$`)
	cargoPackage = pattern(`^\[\[package\]\]\s*(?:#.*)?$`)
	cargoFormat  = pattern(`^version\s*=\s*(\d+)\s*(?:#.*)?$`)
	crateName    = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

type cargoPin struct {
	line                  int
	name, version, source string
	replaced              bool
}

func (pin *cargoPin) record(line string) {
	if cargoReplace.MatchString(line) {
		pin.replaced = true
		return
	}
	identity := cargoField.FindStringSubmatch(line)
	if identity == nil {
		return
	}
	switch identity[1] {
	case "name":
		pin.name = identity[2]
	case "version":
		pin.version = identity[2]
	case "source":
		pin.source = identity[2]
	}
}

// Cargo emits canonical package tables with quoted identities and an integer format version.
func (collected *collection) readCargo(request Request) error {
	pins := []*cargoPin{}
	var format *float64
	var pin *cargoPin
	for index, textLine := range splitLines(request.Text) {
		line := jskit.Trim(textLine)
		if strings.HasPrefix(line, "[") {
			pin = nil
			if cargoPackage.MatchString(line) {
				pin = &cargoPin{line: index + 1}
				pins = append(pins, pin)
			}
			continue
		}
		if pin != nil {
			pin.record(line)
		} else if format == nil && len(pins) == 0 {
			if version := cargoFormat.FindStringSubmatch(line); version != nil {
				number, _ := strconv.ParseFloat(version[1], 64)
				format = &number
			}
		}
	}
	if format == nil || (*format != 3 && *format != 4) {
		shown := "unknown"
		if format != nil {
			shown = jskit.NumberToString(*format)
		}
		return errors.New("Cargo.lock version " + shown + " is not supported; use Cargo lockfile version 3 or 4.")
	}
	for _, found := range pins {
		// Workspace members, the root crate and path dependencies have no source and no registry advisories.
		if found.source == "" && !found.replaced {
			continue
		}
		if found.replaced || !crateName.MatchString(found.name) || !validVersion(found.version) || !publicCargoSources[found.source] {
			collected.result.Skipped.Other++
			continue
		}
		added := pinned(found.name, found.version, found.line)
		added.Ecosystem, added.ProductionReachability = "crates.io", "unknown"
		// The last table of an identity wins.
		if known := collected.byIdentity[added.identity]; known != nil {
			*known = *added
			continue
		}
		collected.add(added)
	}
	return nil
}
