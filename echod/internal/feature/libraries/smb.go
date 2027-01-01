package libraries

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/netguard"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/cloudsoda/go-smb2"
)

const (
	smbPort = "445"

	// Windows/SMB file attribute bits (MS-FSCC 2.6).
	smbAttrHidden uint32 = 0x00000002
	smbAttrSystem uint32 = 0x00000004
)

// Connector opens a share for a library. The default connector dials SMB 2/3 over the LAN; tests
// pass one backed by a local directory.
type Connector interface {
	Connect(ctx context.Context, lib Library) (Share, error)
}

// Entry is one file or folder on a share.
type Entry struct {
	Name    string
	Dir     bool
	Size    int64
	MTime   time.Time
	Hidden  bool
	Symlink bool
}

// ShareFile is an open file on a share, supporting concurrent random-access reads until Close.
type ShareFile interface {
	io.ReaderAt
	Close() error
}

// Share is a mounted share as the library manager uses it: read-only directory listing, stat, open,
// and close.
type Share interface {
	ReadDir(ctx context.Context, dir string) ([]Entry, error)
	Stat(ctx context.Context, path string) (Entry, error)
	Open(ctx context.Context, path string) (ShareFile, error)
	Close() error
}

// linkResolver is an optional interface implemented by shares that expose symbolic links so
// checkLinks can verify every component stays inside the add-on's folder.
type linkResolver interface {
	Lstat(ctx context.Context, path string) (Entry, error)
	Readlink(ctx context.Context, path string) (string, error)
}

// lanAddr is addonapi.LANAddr; a variable for tests.
var lanAddr = addonapi.LANAddr

// dialLAN dials host on port 445 through netguard and refuses anything that is not a private LAN
// address (10/8, 172.16/12, 192.168/16, fc00::/7, or 100.64/10), checked on the address actually
// dialed after DNS resolution.
func dialLAN(ctx context.Context, host string, timeout time.Duration) (net.Conn, error) {
	d := netguard.Dialer(timeout)
	guard := d.Control
	d.Control = func(network, address string, c syscall.RawConn) error {
		if err := guard(network, address, c); err != nil {
			return fmt.Errorf("%w: %v", errLANRefused, err)
		}
		h, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(h)
		if err != nil || !lanAddr(ip) {
			return fmt.Errorf("%w: %s", errLANRefused, h)
		}
		return nil
	}
	return d.DialContext(ctx, "tcp", net.JoinHostPort(host, smbPort))
}

// smbConnector dials real SMB 2/3 shares over the LAN on port 445.
type smbConnector struct {
	dialTimeout time.Duration
}

func (c *smbConnector) timeout() time.Duration {
	if c.dialTimeout > 0 {
		return c.dialTimeout
	}
	return DefaultDialTimeout
}

// Connect dials the library's host on port 445, signs in with SMB 2/3, and mounts its share. For
// authenticated accounts it requires SMB message signing first and falls back only when the server
// does not offer signing; guest sessions cannot be signed under SMB 2/3.
func (c *smbConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	domain, user := splitUser(lib.User)
	if user == "" {
		return c.connectOnce(ctx, lib, "", "", false)
	}
	sh, err := c.connectOnce(ctx, lib, domain, user, true)
	if err != nil && isSigningUnsupported(err) {
		return c.connectOnce(ctx, lib, domain, user, false)
	}
	return sh, err
}

func (c *smbConnector) connectOnce(ctx context.Context, lib Library, domain, user string, requireSigning bool) (Share, error) {
	conn, err := dialLAN(ctx, lib.Host, c.timeout())
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(lib.Host, smbPort)
	d := &smb2.Dialer{
		Negotiator: smb2.Negotiator{
			RequireMessageSigning: requireSigning,
		},
		Initiator: &smb2.NTLMInitiator{
			User:     user,
			Password: lib.Password,
			Domain:   domain,
		},
	}
	sess, err := d.DialConn(ctx, conn, addr)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	sh, err := sess.WithContext(ctx).Mount(lib.Share)
	if err != nil {
		// Bounded like smbShare.Close: a server that stopped answering must not hold the dial.
		lctx, cancel := context.WithTimeout(context.Background(), closeGrace)
		_ = sess.WithContext(lctx).Logoff()
		cancel()
		_ = conn.Close()
		return nil, err
	}
	return &smbShare{conn: conn, sess: sess, share: sh}, nil
}

// splitUser splits an optional "DOMAIN\user" login into domain and user.
func splitUser(raw string) (domain, user string) {
	if d, u, ok := strings.Cut(raw, "\\"); ok {
		return d, u
	}
	return "", raw
}

type smbShare struct {
	conn  net.Conn
	sess  *smb2.Session
	share *smb2.Share
}

func smbPath(p string) string {
	if p == "." {
		return ""
	}
	return p
}

func smbHiddenOrSystem(fi os.FileInfo) bool {
	if st, ok := fi.(*smb2.FileStat); ok {
		return st.FileAttributes&(smbAttrHidden|smbAttrSystem) != 0
	}
	if st, ok := fi.Sys().(*smb2.FileStat); ok {
		return st.FileAttributes&(smbAttrHidden|smbAttrSystem) != 0
	}
	return false
}

func entryFromSMB(fi os.FileInfo) Entry {
	return Entry{
		Name:    fi.Name(),
		Dir:     fi.IsDir(),
		Size:    fi.Size(),
		MTime:   fi.ModTime(),
		Hidden:  smbHiddenOrSystem(fi),
		Symlink: fi.Mode()&os.ModeSymlink != 0,
	}
}

func (s *smbShare) ReadDir(ctx context.Context, dir string) ([]Entry, error) {
	f, err := s.share.WithContext(ctx).Open(smbPath(dir))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, syscall.ENOTDIR
	}
	fis, err := f.Readdir(-1)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(fis))
	for _, item := range fis {
		name := item.Name()
		if name == "." || name == ".." {
			continue
		}
		out = append(out, entryFromSMB(item))
	}
	return out, nil
}

func (s *smbShare) Stat(ctx context.Context, p string) (Entry, error) {
	fi, err := s.share.WithContext(ctx).Stat(smbPath(p))
	if err != nil {
		return Entry{}, err
	}
	return entryFromSMB(fi), nil
}

func (s *smbShare) Lstat(ctx context.Context, p string) (Entry, error) {
	fi, err := s.share.WithContext(ctx).Lstat(smbPath(p))
	if err != nil {
		return Entry{}, err
	}
	return entryFromSMB(fi), nil
}

func (s *smbShare) Readlink(ctx context.Context, p string) (string, error) {
	return s.share.WithContext(ctx).Readlink(smbPath(p))
}

// Open opens p with ctx, which go-smb2 keeps for the file's later reads and its close: the caller
// gives it a context that lives as long as the file (Manager.openFile).
func (s *smbShare) Open(ctx context.Context, p string) (ShareFile, error) {
	return s.share.WithContext(ctx).Open(smbPath(p))
}

// closeGrace bounds the polite unmount and logoff when a connection is closed: a share that stopped
// answering would otherwise hold them (and the operation that found it broken) forever.
const closeGrace = 3 * time.Second

func (s *smbShare) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeGrace)
	defer cancel()
	umount := s.share.WithContext(ctx).Umount()
	logoff := s.sess.WithContext(ctx).Logoff()
	if ctx.Err() != nil {
		// Not answering: the socket going is what matters, not the polite goodbye.
		umount, logoff = nil, nil
	}
	return errors.Join(umount, logoff, s.conn.Close())
}

// DirConnector serves local directories as shares, for tests without a network or SMB server.
// When Shares is non-nil it maps each share name to a directory (and refuses unknown shares with
// errNoSuchShare); otherwise every library connects to Root. Hidden marks relative "/"-separated
// paths that should report SMB hidden or system attributes.
type DirConnector struct {
	Root   string
	Shares map[string]string
	Hidden map[string]bool
}

// NewDirConnector returns a Connector serving root as the share root.
func NewDirConnector(root string) *DirConnector {
	return &DirConnector{Root: root}
}

func (c *DirConnector) Connect(ctx context.Context, lib Library) (Share, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root := c.Root
	if c.Shares != nil {
		var ok bool
		root, ok = c.Shares[lib.Share]
		if !ok {
			return nil, errNoSuchShare
		}
	}
	return &dirShare{root: root, hidden: c.Hidden}, nil
}

type dirShare struct {
	root   string
	hidden map[string]bool
}

func (d *dirShare) fsPath(p string) string {
	if p == "" {
		return d.root
	}
	return filepath.Join(d.root, filepath.FromSlash(p))
}

func (d *dirShare) entry(rel string, fi os.FileInfo) Entry {
	return Entry{
		Name:    fi.Name(),
		Dir:     fi.IsDir(),
		Size:    fi.Size(),
		MTime:   fi.ModTime(),
		Hidden:  d.hidden != nil && d.hidden[rel],
		Symlink: fi.Mode()&os.ModeSymlink != 0,
	}
}

func (d *dirShare) ReadDir(ctx context.Context, dir string) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	des, err := os.ReadDir(d.fsPath(dir))
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(des))
	for _, de := range des {
		fi, err := de.Info()
		if err != nil {
			continue
		}
		out = append(out, d.entry(joinRel(dir, de.Name()), fi))
	}
	return out, nil
}

func (d *dirShare) Stat(ctx context.Context, p string) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	fi, err := os.Stat(d.fsPath(p))
	if err != nil {
		return Entry{}, err
	}
	return d.entry(p, fi), nil
}

func (d *dirShare) Lstat(ctx context.Context, p string) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	fi, err := os.Lstat(d.fsPath(p))
	if err != nil {
		return Entry{}, err
	}
	return d.entry(p, fi), nil
}

func (d *dirShare) Readlink(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return os.Readlink(d.fsPath(p))
}

func (d *dirShare) Open(ctx context.Context, p string) (ShareFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return os.Open(d.fsPath(p))
}

func (d *dirShare) Close() error { return nil }
