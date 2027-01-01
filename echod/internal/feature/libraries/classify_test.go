package libraries

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/cloudsoda/go-smb2"
)

type fakeConnector struct {
	connect func(ctx context.Context, lib Library) (Share, error)
}

func (f fakeConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	return f.connect(ctx, lib)
}

type fakeShare struct {
	readDir func(ctx context.Context, dir string) ([]Entry, error)
	stat    func(ctx context.Context, path string) (Entry, error)
	open    func(ctx context.Context, path string) (ShareFile, error)
	close   func() error
}

func (f *fakeShare) ReadDir(ctx context.Context, dir string) ([]Entry, error) {
	if f.readDir != nil {
		return f.readDir(ctx, dir)
	}
	return nil, nil
}

func (f *fakeShare) Stat(ctx context.Context, path string) (Entry, error) {
	if f.stat != nil {
		return f.stat(ctx, path)
	}
	return Entry{}, os.ErrNotExist
}

func (f *fakeShare) Open(ctx context.Context, path string) (ShareFile, error) {
	if f.open != nil {
		return f.open(ctx, path)
	}
	return nil, os.ErrNotExist
}

func (f *fakeShare) Close() error {
	if f.close != nil {
		return f.close()
	}
	return nil
}

func TestClassifyFailures(t *testing.T) {
	baseLib := Library{
		Name:     "NAS",
		Host:     "nas.local",
		Share:    "games",
		Folder:   "roms",
		User:     "owner-user",
		Password: "top-secret-password",
	}

	cases := []struct {
		name      string
		connErr   error
		listErr   error
		wantParts []string
	}{
		{
			name:      "dns does not resolve",
			connErr:   &net.DNSError{Err: "no such host", Name: "nas.local", IsNotFound: true},
			wantParts: []string{"nas.local", "does not resolve"},
		},
		{
			name:      "connection refused",
			connErr:   &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED},
			wantParts: []string{"cannot reach", "nas.local", "port 445", "IoT network"},
		},
		{
			name:      "no route to host",
			connErr:   &net.OpError{Op: "dial", Net: "tcp", Err: syscall.EHOSTUNREACH},
			wantParts: []string{"cannot reach", "nas.local", "IoT network"},
		},
		{
			name:      "dial timeout",
			connErr:   context.DeadlineExceeded,
			wantParts: []string{"cannot reach", "nas.local", "port 445", "IoT network"},
		},
		{
			name:      "off-lan refused",
			connErr:   errLANRefused,
			wantParts: []string{"nas.local", "local network"},
		},
		{
			name:      "wrong password ntstatus",
			connErr:   &smb2.ResponseError{Code: ntStatusLogonFailure},
			wantParts: []string{"user or password is wrong"},
		},
		{
			name:      "no such user ntstatus",
			connErr:   &smb2.ResponseError{Code: ntStatusNoSuchUser},
			wantParts: []string{"user or password is wrong"},
		},
		{
			name:      "no such share ntstatus",
			connErr:   &smb2.ResponseError{Code: ntStatusBadNetworkName},
			wantParts: []string{"no share", "games", "nas.local"},
		},
		{
			name:      "access denied on share",
			connErr:   &smb2.ResponseError{Code: ntStatusAccessDenied},
			wantParts: []string{"cannot open the share", "games"},
		},
		{
			name:      "missing folder ntstatus",
			listErr:   &smb2.ResponseError{Code: ntStatusObjectNameNotFound},
			wantParts: []string{"signed in", "folder", "roms", "not there"},
		},
		{
			name:      "missing folder os err",
			listErr:   os.ErrNotExist,
			wantParts: []string{"signed in", "folder", "roms", "not there"},
		},
		{
			name:      "access denied on folder",
			listErr:   os.ErrPermission,
			wantParts: []string{"signed in", "cannot open the folder", "roms"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			conn := fakeConnector{
				connect: func(context.Context, Library) (Share, error) {
					if tc.connErr != nil {
						return nil, tc.connErr
					}
					return &fakeShare{
						readDir: func(context.Context, string) ([]Entry, error) {
							return nil, tc.listErr
						},
					}, nil
				},
			}
			m := newTestManager(t, conn)
			err := m.Test(context.Background(), baseLib)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			msg := strings.ToLower(err.Error())
			for _, part := range tc.wantParts {
				if !strings.Contains(msg, strings.ToLower(part)) {
					t.Errorf("error %q missing %q", err.Error(), part)
				}
			}
			if strings.Contains(err.Error(), baseLib.Password) || strings.Contains(err.Error(), baseLib.User) {
				t.Errorf("error leaked credentials: %q", err.Error())
			}
		})
	}
}

func TestMissingFolderWithDirConnector(t *testing.T) {
	m := newTestManager(t, NewDirConnector(t.TempDir()))
	err := m.Test(context.Background(), Library{
		Host:   "nas.local",
		Share:  "games",
		Folder: "missing/sub",
	})
	if err == nil {
		t.Fatal("expected error for missing folder")
	}
	if !strings.Contains(err.Error(), "signed in") || !strings.Contains(err.Error(), "missing/sub") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestClassifyShareNotFoundWithDirConnector(t *testing.T) {
	conn := &DirConnector{Shares: map[string]string{"music": t.TempDir()}}
	m := newTestManager(t, conn)
	err := m.Test(context.Background(), Library{
		Host:  "nas.local",
		Share: "games",
	})
	if err == nil || !strings.Contains(err.Error(), "no share") || !strings.Contains(err.Error(), "games") {
		t.Fatalf("unexpected error: %v", err)
	}
	if errors.Is(err, errNoSuchShare) {
		t.Errorf("expected plain owner sentence, not raw sentinel: %v", err)
	}
}
