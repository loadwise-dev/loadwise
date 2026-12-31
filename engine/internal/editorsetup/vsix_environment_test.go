package editorsetup

// The C library the package needs, and the network settings its download follows.

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

// programWithLoader is the smallest 64-bit ELF file that names loader.
func programWithLoader(t *testing.T, loader string) string {
	t.Helper()
	header := elf.Header64{Type: uint16(elf.ET_DYN), Machine: uint16(elf.EM_X86_64), Version: uint32(elf.EV_CURRENT),
		Phoff: 64, Ehsize: 64, Phentsize: 56, Phnum: 1}
	copy(header.Ident[:], elf.ELFMAG)
	header.Ident[elf.EI_CLASS], header.Ident[elf.EI_DATA] = byte(elf.ELFCLASS64), byte(elf.ELFDATA2LSB)
	header.Ident[elf.EI_VERSION] = byte(elf.EV_CURRENT)
	size := uint64(len(loader) + 1)
	segment := elf.Prog64{Type: uint32(elf.PT_INTERP), Off: 120, Filesz: size, Memsz: size}
	var content bytes.Buffer
	for _, part := range []any{header, segment, []byte(loader + "\x00")} {
		if err := binary.Write(&content, binary.LittleEndian, part); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "program")
	put(t, file, content.String())
	return file
}

func TestTheLoaderOfAProgramTellsTheLibrary(t *testing.T) {
	glibc := programWithLoader(t, "/lib64/ld-linux-x86-64.so.2")
	musl := programWithLoader(t, "/lib/ld-musl-x86_64.so.1")
	script := filepath.Join(t.TempDir(), "node")
	put(t, script, "#!/bin/sh\n")
	for _, check := range []struct {
		programs []string
		musl     bool
	}{{[]string{glibc, musl}, false}, {[]string{musl, glibc}, true}, {[]string{script, musl}, true}, {[]string{"", script}, false}} {
		if got := usesMusl(check.programs...); got != check.musl {
			t.Errorf("%v: %v", check.programs, got)
		}
	}
}

func TestReleaseClientFollowsNodeSettings(t *testing.T) {
	for _, name := range []string{"NODE_EXTRA_CA_CERTS", "NODE_OPTIONS", "NODE_USE_ENV_PROXY", "NO_PROXY", "no_proxy", "http_proxy"} {
		t.Setenv(name, "")
	}
	t.Setenv("NODE_TLS_REJECT_UNAUTHORIZED", "0")
	answer := http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/moved" {
			http.Redirect(writer, request, "/file", http.StatusFound)
		}
	})
	secure := httptest.NewTLSServer(answer)
	defer secure.Close()
	reaches := func(address string) bool {
		response, err := releaseClient().Get(address)
		if err != nil {
			return false
		}
		_ = response.Body.Close()
		return response.StatusCode == http.StatusOK
	}
	if reaches(secure.URL) {
		t.Error("an unknown certificate was accepted")
	}
	certificate := filepath.Join(t.TempDir(), "ca.pem")
	put(t, certificate, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: secure.Certificate().Raw})))
	t.Setenv("NODE_EXTRA_CA_CERTS", certificate)
	if !reaches(secure.URL + "/moved") {
		t.Error("the extra certificate was not trusted, or the redirect not followed")
	}
	proxy := httptest.NewServer(answer)
	defer proxy.Close()
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("NODE_OPTIONS", "--use-env-proxy")
	if !reaches("http://release.invalid/") {
		t.Error("the proxy was not used")
	}
}
