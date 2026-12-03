package libraries

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
	"github.com/cloudsoda/go-smb2"
)

// NTSTATUS codes returned by SMB2/3 servers that map to distinct owner-facing or API-level causes.
const (
	ntStatusNoSuchFile         uint32 = 0xC000000F
	ntStatusAccessDenied       uint32 = 0xC0000022
	ntStatusObjectNameInvalid  uint32 = 0xC0000033
	ntStatusObjectNameNotFound uint32 = 0xC0000034
	ntStatusObjectPathNotFound uint32 = 0xC000003A
	ntStatusNoSuchUser         uint32 = 0xC0000064
	ntStatusWrongPassword      uint32 = 0xC000006A
	ntStatusLogonFailure       uint32 = 0xC000006D
	ntStatusAccountRestriction uint32 = 0xC000006E
	ntStatusPasswordExpired    uint32 = 0xC0000071
	ntStatusAccountDisabled    uint32 = 0xC0000072
	ntStatusBadNetworkPath     uint32 = 0xC00000BE
	ntStatusNetworkNameDeleted uint32 = 0xC00000C9
	ntStatusBadNetworkName     uint32 = 0xC00000CC
	ntStatusNotADirectory      uint32 = 0xC0000103
	ntStatusAccountLockedOut   uint32 = 0xC0000234
)

// Sentinel errors used by both the SMB connector and fake test connectors to distinguish failure
// classes without leaking credentials.
var (
	errLANRefused  = errors.New("address is not on the local network")
	errAuthFailed  = errors.New("authentication failed")
	errNoSuchShare = errors.New("no such share")
)

type testStage int

const (
	stageConnect testStage = iota
	stageList
)

func smbStatusCode(err error) (uint32, bool) {
	var re *smb2.ResponseError
	if errors.As(err, &re) {
		return re.Code, true
	}
	return 0, false
}

func isNotFound(err error) bool {
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	code, ok := smbStatusCode(err)
	if !ok {
		return false
	}
	switch code {
	case ntStatusNoSuchFile, ntStatusObjectNameNotFound, ntStatusObjectPathNotFound, ntStatusObjectNameInvalid:
		return true
	}
	return false
}

func isNotDir(err error) bool {
	if errors.Is(err, syscall.ENOTDIR) {
		return true
	}
	code, ok := smbStatusCode(err)
	return ok && code == ntStatusNotADirectory
}

func isAuthError(err error) bool {
	if errors.Is(err, errAuthFailed) {
		return true
	}
	code, ok := smbStatusCode(err)
	if !ok {
		return false
	}
	switch code {
	case ntStatusLogonFailure, ntStatusWrongPassword, ntStatusNoSuchUser,
		ntStatusAccountRestriction, ntStatusPasswordExpired, ntStatusAccountDisabled,
		ntStatusAccountLockedOut:
		return true
	}
	return false
}

func isNoShareError(err error) bool {
	if errors.Is(err, errNoSuchShare) {
		return true
	}
	code, ok := smbStatusCode(err)
	return ok && (code == ntStatusBadNetworkName || code == ntStatusBadNetworkPath)
}

func isAccessDenied(err error) bool {
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	code, ok := smbStatusCode(err)
	return ok && code == ntStatusAccessDenied
}

func isDNSError(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr)
}

func isUnreachableError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	for _, errno := range []syscall.Errno{
		syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.ENETUNREACH,
		syscall.ETIMEDOUT, syscall.EHOSTDOWN,
	} {
		if errors.Is(err, errno) {
			return true
		}
	}
	var opErr *net.OpError
	return errors.As(err, &opErr)
}

func isSigningUnsupported(err error) bool {
	if err == nil || isDNSError(err) || isAuthError(err) || isNoShareError(err) || errors.Is(err, errLANRefused) {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "signing")
}

// isAppError reports whether err is a definitive response from the share or caller (not found, not
// a folder, access denied, bad request, or canceled context) rather than a broken connection worth
// reconnecting over.
func isAppError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *addonapi.Error
	if errors.As(err, &apiErr) {
		return true
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	return isNotFound(err) || isNotDir(err) || isAccessDenied(err)
}

// isShareUnreachable reports whether err indicates the share could not be reached rather than a
// definitive answer from the share or caller such as not-found, not-a-folder, access denied, wrong
// credentials, missing share, bad request, or a canceled context.
func isShareUnreachable(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, serve.ErrLibraryUnreachable) {
		return true
	}
	if isAppError(err) || isAuthError(err) || isNoShareError(err) || errors.Is(err, errLANRefused) {
		return false
	}
	return true
}

// mapAPIError turns a share or path error into one of the add-on API's error codes: not_found for
// missing paths, bad_request for invalid paths or non-folders, and unavailable for connection or
// share failures.
func mapAPIError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *addonapi.Error
	if errors.As(err, &apiErr) {
		return apiErr
	}
	if isNotFound(err) {
		return serve.ErrLibraryNotFound
	}
	if isNotDir(err) {
		return addonapi.Errorf(addonapi.CodeBadRequest, "the path is not a folder")
	}
	return serve.ErrLibraryUnreachable
}

// classifyTestError turns a failure from Test into a plain sentence an owner can act on, never
// quoting the password or user name.
func classifyTestError(stage testStage, lib Library, err error) error {
	switch {
	case errors.Is(err, errLANRefused):
		return fmt.Errorf("cannot reach %s: libraries must be on the local network", lib.Host)
	case isDNSError(err):
		return fmt.Errorf("the name %q does not resolve on this network", lib.Host)
	case isAuthError(err):
		return errors.New("the share said the user or password is wrong")
	case isNoShareError(err):
		return fmt.Errorf("there is no share %q on %s", lib.Share, lib.Host)
	case stage == stageList && (isNotFound(err) || isNotDir(err)):
		if lib.Folder != "" {
			return fmt.Errorf("signed in, but the folder %q is not there", lib.Folder)
		}
		return fmt.Errorf("signed in, but the share %q could not be listed", lib.Share)
	case isAccessDenied(err):
		if stage == stageList && lib.Folder != "" {
			return fmt.Errorf("signed in, but this account cannot open the folder %q", lib.Folder)
		}
		return fmt.Errorf("signed in, but this account cannot open the share %q on %s", lib.Share, lib.Host)
	case isUnreachableError(err):
		return fmt.Errorf("cannot reach %s from this device (no route, or port 445 closed or blocked: a device on an IoT network often cannot reach the home network)", lib.Host)
	case errors.Is(err, context.Canceled):
		return errors.New("the test was canceled")
	case stage == stageConnect:
		return fmt.Errorf("cannot reach %s from this device (no route, or port 445 closed or blocked: a device on an IoT network often cannot reach the home network)", lib.Host)
	default:
		if lib.Folder != "" {
			return fmt.Errorf("signed in, but the folder %q could not be read", lib.Folder)
		}
		return fmt.Errorf("signed in, but the share %q could not be read", lib.Share)
	}
}
