package editorsetup

// The download half of lib/editor/release-vsix.ts; the release tool keeps its own.

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/depscan"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

const (
	repository      = "loadwise-dev/loadwise"
	metadataTimeout = 30 * time.Second
	downloadTimeout = 5 * time.Minute
	maxReleaseBytes = 16 * 1024 * 1024
	httpDateLayout  = "Mon, 02 Jan 2006 15:04:05 GMT"
)

// currentTarget is the package for this system. nodePath is the Node whose C library decides on Linux.
func currentTarget(architecture, nodePath string) (string, error) {
	platform := nodePlatform()
	if (platform != "win32" && platform != "darwin" && platform != "linux") || (architecture != "x64" && architecture != "arm64") {
		return "", errors.New("No official Loadwise editor package for " + platform + "-" + architecture + ".")
	}
	if runtime.GOOS == "linux" && usesMusl(nodePath, "/bin/sh") {
		return "", errors.New("The official Linux editor package requires glibc.")
	}
	return platform + "-" + architecture, nil
}

// usesMusl asks the first of the programs that names its loader. A musl loader on the disk proves nothing: a glibc
// system can have the musl package installed.
func usesMusl(programs ...string) bool {
	for _, program := range programs {
		if loader := programLoader(program); loader != "" {
			return strings.HasPrefix(path.Base(loader), "ld-musl-")
		}
	}
	return false
}

// programLoader is the dynamic loader an ELF program starts with; "" for a static program or any other file.
func programLoader(program string) string {
	file, err := elf.Open(program)
	if err != nil {
		return ""
	}
	defer file.Close()
	for _, segment := range file.Progs {
		if segment.Type != elf.PT_INTERP {
			continue
		}
		name, err := io.ReadAll(segment.Open())
		if err != nil {
			return ""
		}
		return strings.TrimRight(string(name), "\x00")
	}
	return ""
}

var (
	wholeNumber = lazyregexp.MustCompile(`^\d+$`)
	sha256Sum   = lazyregexp.MustCompile(`(?i)^sha256:[a-f0-9]{64}$`)
)

func rateLimitGuidance(headers http.Header) string {
	retryAfter := headers.Get("retry-after")
	if seconds, err := strconv.ParseUint(retryAfter, 10, 53); err == nil {
		return fmt.Sprintf("Retry the same setup command in %d seconds.", seconds)
	}
	retryTime, err := http.ParseTime(retryAfter)
	if err != nil {
		reset := headers.Get("x-ratelimit-reset")
		seconds, numberErr := strconv.ParseInt(reset, 10, 64)
		if !wholeNumber.MatchString(reset) || numberErr != nil || seconds > math.MaxInt32*100 {
			return "Retry the same setup command after the rate limit resets."
		}
		retryTime = time.Unix(seconds, 0)
	}
	return "Retry the same setup command after " + retryTime.UTC().Format(httpDateLayout) + "."
}

func rateLimited(response *http.Response) bool {
	return response.StatusCode == http.StatusTooManyRequests || (response.StatusCode == http.StatusForbidden &&
		(response.Header.Get("x-ratelimit-remaining") == "0" || len(response.Header.Values("retry-after")) > 0))
}

// releaseClient follows redirects, since GitHub hands a release file over to its storage host.
var releaseClient = func() *http.Client {
	return &http.Client{Transport: depscan.NodeTransport(os.Getenv)}
}

func request(client *http.Client, timeout time.Duration, address string, accept string) (*http.Response, context.CancelFunc, error) {
	limited, cancel := context.WithTimeout(context.Background(), timeout)
	asked, err := http.NewRequestWithContext(limited, http.MethodGet, address, nil)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	if accept != "" {
		asked.Header.Set("Accept", accept)
	}
	response, err := client.Do(asked)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return response, func() { _ = response.Body.Close(); cancel() }, nil
}

func ok(response *http.Response) bool { return response.StatusCode >= 200 && response.StatusCode < 300 }

func downloadVsix(client *http.Client, destination, version, target string) error {
	tag := "v" + version
	filename := "loadwise-" + version + "-" + target + ".vsix"
	releasePage := "https://github.com/" + repository + "/releases/tag/" + url.PathEscape(tag)
	release, done, err := request(client, metadataTimeout,
		"https://api.github.com/repos/"+repository+"/releases/tags/"+url.PathEscape(tag), "application/vnd.github+json")
	if err != nil {
		return err
	}
	defer done()
	switch {
	case release.StatusCode == http.StatusNotFound:
		return errors.New("Loadwise release " + tag + " is not public (GitHub HTTP 404). It may still be pending. Retry the same setup command after publication. See " + releasePage + ".")
	case rateLimited(release):
		return errors.New("GitHub rate limit for Loadwise release " + tag + ". " + rateLimitGuidance(release.Header) + " See " + releasePage + ".")
	case !ok(release):
		return fmt.Errorf("Cannot read Loadwise release %s (GitHub HTTP %d). Use --vsix <file> with a local build or release asset.", tag, release.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(release.Body, maxReleaseBytes))
	if err != nil {
		return err
	}
	metadata, parsed := parseObject(string(body))
	var asset *jsv.Object
	if parsed && metadata.Str("tag_name") == tag {
		assets, _ := metadata.Array("assets")
		for _, item := range assets {
			if candidate, isObject := item.(*jsv.Object); isObject && candidate.Str("name") == filename {
				asset = candidate
				break
			}
		}
	}
	if asset == nil {
		return errors.New("Release " + tag + " has no " + filename + ". Check " + releasePage + " and report the missing asset if it is absent.")
	}
	expected := asset.Str("digest")
	size, numeric := asset.Number("size")
	if !sha256Sum.MatchString(expected) || !numeric || size != math.Trunc(size) || size > 1<<53-1 || size <= 0 {
		return errors.New("GitHub did not provide a valid SHA-256 digest and size for " + filename + ".")
	}
	download, downloaded, err := request(client, downloadTimeout,
		"https://github.com/"+repository+"/releases/download/"+url.PathEscape(tag)+"/"+url.PathEscape(filename), "")
	if err != nil {
		return err
	}
	defer downloaded()
	if rateLimited(download) {
		return errors.New("GitHub rate limit downloading " + filename + ". " + rateLimitGuidance(download.Header) + " See " + releasePage + ".")
	}
	if !ok(download) {
		return fmt.Errorf("Cannot download %s (GitHub HTTP %d).", filename, download.StatusCode)
	}
	return saveVerified(download.Body, destination, filename, int64(size), strings.ToLower(expected))
}

func saveVerified(body io.Reader, destination, filename string, size int64, expected string) (failure error) {
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if failure != nil {
			_ = os.Remove(destination)
		}
	}()
	digest := sha256.New()
	written, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(body, size+1))
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}
	if written > size {
		return errors.New("Downloaded size exceeds the release size for " + filename + ".")
	}
	if written != size || "sha256:"+hex.EncodeToString(digest.Sum(nil)) != expected {
		return errors.New("Release integrity check failed for " + filename + ".")
	}
	return nil
}
