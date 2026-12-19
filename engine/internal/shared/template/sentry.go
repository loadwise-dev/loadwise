// Port of lib/shared/system/sentry.ts.
// Opt-in Sentry crash reporting sends diagnostic metadata about Loadwise itself.
//
// Only the parts that read values are ported. Building and sending an envelope (buildEnvelope, reportCrash,
// installGlobalCrashHandlers, resolveCrashReportTarget), reading a Node stack trace (sanitizeStack, parseFrame,
// normalizeLocationPath) and the process-wide handlers use Node's process, fetch and crypto and stay in Node.
package template

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

var expectedCliErrorPattern = jsre.MustCompile(`^(?:Usage:|Unknown (?:option|.*rule|--)|Choose (?:either |one of )|Option '[^']+' argument|Pass one checker name|Expected (?:an existing|a project directory|a project-relative path|a nonempty)|--[a-z][a-z-]* (?:must be|is only valid|cannot be combined|supports|accepts|is read-only|apply to)|Invalid |Cannot (?:combine|load) |Cannot find (?:tsconfig|jsconfig|config|project|file|directory)\b|No (?:tsconfig|inputs were found|supported source files|package-lock\.json|such project directory:)|Baseline not found:|ENOENT:|error TS\d+:|Option '[^']+' must be|Unsupported |.* must be an array\.|check never changes (?:source )?files\.|--uncommitted requires a Git repository|fix accepts at most one project directory\.|Project directory ".*" (?:does not exist|is not a directory)\.|Workspace packages are missing|Trace file contains invalid JSON|The Sublime package link at .* has a missing target.|Initialize local review history|The (?:Performance|Reliability|Maintainability|Security|Accessibility) scan did not complete|.*\.findings contains a finding)`, "")

// onlyDigits is `/^\d+$/` for a path segment.
var onlyDigits = regexp.MustCompile(`^[0-9]+$`)

// parsedDsn is ParsedDsn.
type parsedDsn struct {
	envelopeUrl string
	authHeader  string
}

// CliUsageError is the error a CLI usage, flag or input validation failure throws.
type CliUsageError struct {
	Message string
}

func (e *CliUsageError) Error() string {
	return e.Message
}

// parseSentryDsn parses a Sentry DSN into its Envelope endpoint URL and X-Sentry-Auth header. It returns nil when the
// DSN is empty or malformed.
func parseSentryDsn(fileSystem vfs.FS, dsn string) *parsedDsn {
	trimmed := jskit.Trim(dsn)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil
	}
	hostname := parsed.Hostname()
	if strings.Contains(parsed.Host, "[") {
		hostname = "[" + hostname + "]"
	}
	address := net.ParseIP(hostname)
	isIPv4 := address != nil && address.To4() != nil && !strings.Contains(hostname, ":")
	loopback := hostname == "localhost" || hostname == "[::1]" || (isIPv4 && strings.HasPrefix(hostname, "127."))
	protocol := parsed.Scheme + ":"
	username := ""
	if parsed.User != nil {
		username = parsed.User.Username()
	}
	if (protocol != "https:" && !(protocol == "http:" && loopback)) || username == "" || hostname == "" {
		return nil
	}
	var segments []string
	for _, segment := range strings.Split(parsed.EscapedPath(), "/") {
		if segment != "" {
			segments = append(segments, segment)
		}
	}
	if len(segments) == 0 {
		return nil
	}
	projectID := segments[len(segments)-1]
	segments = segments[:len(segments)-1]
	if projectID == "" || !onlyDigits.MatchString(projectID) {
		return nil
	}
	prefix := ""
	if len(segments) > 0 {
		prefix = "/" + strings.Join(segments, "/")
	}
	return &parsedDsn{
		envelopeUrl: protocol + "//" + parsed.Host + prefix + "/api/" + projectID + "/envelope/",
		authHeader:  "Sentry sentry_version=7, sentry_client=loadwise/" + sharedcore.PackageManifest(fileSystem).Version + ", sentry_key=" + username,
	}
}

// isExpectedCliError is true for expected CLI usage, flag, or input validation errors that should not page Sentry.
func isExpectedCliError(err error) bool {
	var usageError *CliUsageError
	if errors.As(err, &usageError) {
		return true
	}
	if system.ErrorCode(err) == "ERR_PARSE_ARGS_INVALID_OPTION_VALUE" {
		return true
	}
	message := describeCrash(err)
	if strings.HasPrefix(message, "Could not inspect the repository's git filters.") {
		return true
	}
	return expectedCliErrorPattern.Test(jskit.Trim(message))
}

// describeCrash formats a thrown value for stderr; unprintable values must not stop the exit-2 path.
func describeCrash(err error) string {
	return system.TerminalSafe(system.ErrorMessage(err))
}
