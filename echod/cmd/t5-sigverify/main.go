// Command t5-sigverify is the boot ramdisk's own check of a downloaded 4.9 system, on an Echo Dot 4th gen
// that runs 6.18 and goes back to 4.9 (init-brownie, the return mode).
//
// The ramdisk empties slot a and unpacks a release tarball in it, with no network and nobody watching. The
// files it works from were staged on writable storage, so hashes staged beside them prove nothing. This tool
// believes only a manifest the release key signed, and takes the tarball's hash and size from there.
//
//	t5-sigverify ready                                 whether this build can take any release (exit status)
//	t5-sigverify check  [-new [-trusted-time]] STORE   check everything, print what the manifest says
//	t5-sigverify list   STORE                          check everything, print the tree's file list
//	t5-sigverify unpack STORE DIR                      check everything, unpack into the empty DIR
//
// -new is for a return that has destroyed nothing yet: only then does the oldest release allowed count, and
// with -trusted-time the manifest's expiry. Later, finishing is the only safe way, also with a boot image
// that was repaired and asks for a newer release.
//
// The tarball is read into memory once, at the size the manifest gives, and hashed there. Everything after
// that, the listing and the unpacking, reads that copy and never the file again: no byte that has not been
// checked reaches the disk, whatever happens to the file.
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// releaseKey is internal/update's; a test holds the two equal. That package is not imported: it would
	// bring the whole HTTP client into the ramdisk.
	releaseKey = "KVUuQUbhyKwPBbIneqFEvXYSI+3Hkfu/heCTy5YNVMk="

	// floor is the oldest 4.9 release a return may install, "v1.2.3": the first that can finish the return on
	// its side. The kernel build sets it (T5_RETURN_FLOOR). Empty refuses every release.
	floor = ""
)

const (
	board  = "brownie"
	rootfs = "arm-brownie"
	// maxSmall bounds the files read whole: the manifest, its signature and the records.
	maxSmall = 1 << 20
	// maxTarball bounds the tarball, which is held in memory: a release's is about 44 MB, a Dot 4 has 512.
	maxTarball = 128 << 20
)

type binary struct {
	SHA256         string `json:"sha256"`
	Size           int64  `json:"size"`
	TreeFlashBytes int64  `json:"tree_flash_bytes"`
}

type manifest struct {
	Version string            `json:"version"`
	Rootfs  map[string]binary `json:"rootfs"`
	Expires time.Time         `json:"expires"`
}

var errNoFloor = errors.New("this build names no oldest release for a return, so it refuses every one")

func main() {
	if err := run(os.Args[1:], os.Stdout, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "t5-sigverify:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer, now time.Time) error {
	usage := errors.New("usage: t5-sigverify ready | check [-new [-trusted-time]] STORE | list STORE | unpack STORE DIR")
	least, set := version(floor)
	if len(args) == 1 && args[0] == "ready" {
		if !set {
			return errNoFloor
		}
		return nil
	}
	if len(args) < 2 {
		return usage
	}
	cmd, args := args[0], args[1:]
	var fresh, trusted bool
	if cmd == "check" && args[0] == "-new" {
		fresh, args = true, args[1:]
		if len(args) > 0 && args[0] == "-trusted-time" {
			trusted, args = true, args[1:]
		}
	}
	if want := map[string]int{"check": 1, "list": 1, "unpack": 2}[cmd]; want == 0 || len(args) != want {
		return usage
	}
	m, entry, auth, err := authorized(args[0])
	if err != nil {
		return err
	}
	if fresh {
		if !set {
			return errNoFloor
		}
		if have, ok := version(m.Version); !ok || less(have, least) {
			return fmt.Errorf("release %q is older than %s, the first that can finish a return", m.Version, floor)
		}
	}
	if trusted && !m.Expires.IsZero() && !now.Before(m.Expires) {
		return fmt.Errorf("the manifest for %s expired at %s", m.Version, m.Expires.UTC().Format(time.RFC3339))
	}
	tarball, err := signedTarball(filepath.Join(args[0], "return-49", "tree.tar"), entry)
	if err != nil {
		return err
	}
	list, err := walk(tarball, nil)
	if err != nil {
		return err
	}
	if sum := sha256.Sum256([]byte(list)); hex.EncodeToString(sum[:]) != auth["tree_list_sha256"] {
		return errors.New("the tarball's file list is not the one auth names")
	}
	w := bufio.NewWriter(out)
	switch cmd {
	case "check":
		fmt.Fprintf(w, "version=%s\ntar_sha256=%s\ntar_size=%d\ntree_flash_bytes=%d\n", m.Version, entry.SHA256, entry.Size, entry.TreeFlashBytes)
	case "list":
		w.WriteString(list)
	case "unpack":
		if err := unpack(tarball, args[1]); err != nil {
			return err
		}
	}
	return w.Flush()
}

// authorized is the signed manifest, its entry for this board and the return's record, once they all belong
// together: the release key signed the manifest, the record names it by hash, and the record, the phase and
// the gate carry one transaction id.
func authorized(store string) (m manifest, entry binary, auth map[string]string, err error) {
	dir := filepath.Join(store, "return-49")
	read := func(p string) []byte {
		var b []byte
		if err == nil {
			b, err = readSmall(p)
		}
		return b
	}
	raw, sig := read(filepath.Join(dir, "manifest.json")), read(filepath.Join(dir, "manifest.json.sig"))
	auth = records(read(filepath.Join(dir, "auth")))
	gate := records(read(filepath.Join(store, "migrating-618")))
	phase := map[string]string{}
	line, _, _ := strings.Cut(string(read(filepath.Join(dir, "phase"))), "\n")
	for _, w := range strings.Fields(line) {
		if k, v, ok := strings.Cut(w, "="); ok {
			phase[k] = v
		}
	}
	if err != nil {
		return
	}
	bad := func(format string, a ...any) (manifest, binary, map[string]string, error) {
		return manifest{}, binary{}, nil, fmt.Errorf(format, a...)
	}
	key, kerr := base64.StdEncoding.DecodeString(releaseKey)
	s, serr := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if kerr != nil || len(key) != ed25519.PublicKeySize || serr != nil || len(s) != ed25519.SignatureSize {
		return bad("the manifest signature is malformed")
	}
	if !ed25519.Verify(key, raw, s) {
		return bad("the manifest is not signed by the release key")
	}
	sum := sha256.Sum256(raw)
	switch id := auth["id"]; {
	case auth["kind"] != "manifest" || auth["board"] != board:
		return bad("the return's record is not for a downloaded %s system", board)
	case auth["manifest_sha256"] != hex.EncodeToString(sum[:]):
		return bad("the return's record names another manifest")
	case id == "" || phase["id"] != id || gate["id"] != id || gate["direction"] != "return":
		return bad("the record, the phase and the gate are not of one return")
	}
	if e := json.Unmarshal(raw, &m); e != nil {
		return bad("the manifest is not readable: %v", e)
	}
	entry = m.Rootfs[rootfs]
	if len(entry.SHA256) != 64 || entry.Size <= 0 || entry.TreeFlashBytes <= 0 {
		return bad("release %s names no %s system with its hash, size and size on flash", m.Version, board)
	}
	return m, entry, auth, nil
}

// signedTarball is the staged tarball's bytes, once they are the ones the release signed.
func signedTarball(p string, entry binary) ([]byte, error) {
	if entry.Size > maxTarball {
		return nil, fmt.Errorf("the release's %s system is too large (%d bytes)", board, entry.Size)
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, entry.Size)
	if _, err = io.ReadFull(f, b); err == nil {
		// one more byte, and the file is longer than the signed one
		if n, _ := f.Read(make([]byte, 1)); n == 0 {
			if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) == entry.SHA256 {
				return b, nil
			}
		}
	} else if !errors.Is(err, io.ErrUnexpectedEOF) && err != io.EOF {
		return nil, err
	}
	return nil, errors.New("the staged tarball is not the one the release signed")
}

func readSmall(p string) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxSmall+1))
	if err == nil && len(b) > maxSmall {
		err = fmt.Errorf("%s is too large", p)
	}
	return b, err
}

// records reads key=value lines. The first of a key counts, as in the ramdisk's shell.
func records(b []byte) map[string]string {
	out := map[string]string{}
	for ln := range strings.Lines(string(b)) {
		if k, v, ok := strings.Cut(strings.TrimSuffix(ln, "\n"), "="); ok {
			if _, had := out[k]; !had {
				out[k] = v
			}
		}
	}
	return out
}

// version reads exactly "v1.2.3" (the v is optional).
func version(s string) (v [3]int, ok bool) {
	p := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(p) != 3 {
		return v, false
	}
	for i, x := range p {
		n, err := strconv.ParseUint(x, 10, 31)
		if err != nil {
			return v, false
		}
		v[i] = int(n)
	}
	return v, true
}

func less(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// walk reads the checked tarball and returns the file list the ramdisk makes of an unpacked tree (rp_tree_list): sorted, "<sha256>  <path>" for a file and
// "l  <path>  <target>" for a symlink. Folders are not in it. put, when set, gets each entry as it is read:
// the names it gets have passed the checks here, so what is listed and what is written cannot differ.
//
// Only folders, files, symlinks and hard links to an earlier file are taken, each name once, and only below a
// folder the tarball itself made.
func walk(tarball []byte, put func(h *tar.Header, name, link string, r io.Reader) error) (string, error) {
	kind := map[string]byte{".": tar.TypeDir}
	rows := map[string]string{} // by "./path", what the ramdisk sorts
	err := func() error {
		z, err := gzip.NewReader(bytes.NewReader(tarball))
		if err != nil {
			return err
		}
		t := tar.NewReader(z)
		for {
			h, err := t.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return err
			}
			name, err := clean(h.Name)
			if err != nil {
				return err
			}
			if name == "." && h.Typeflag == tar.TypeDir {
				if put != nil {
					if err := put(h, name, "", nil); err != nil {
						return err
					}
				}
				continue
			}
			if _, had := kind[name]; had {
				return fmt.Errorf("%q is in the tarball twice", name)
			}
			if kind[path.Dir(name)] != tar.TypeDir {
				return fmt.Errorf("%q is not below a folder of the tarball", name)
			}
			for k := range h.PAXRecords {
				if strings.HasPrefix(k, "SCHILY.xattr.") || strings.HasPrefix(k, "LIBARCHIVE.xattr.") {
					return fmt.Errorf("%q has extended attributes, which are not restored", name)
				}
			}
			var link string
			var body io.Reader
			var file = sha256.New()
			switch h.Typeflag {
			case tar.TypeDir:
			case tar.TypeReg:
				body = io.TeeReader(t, file)
			case tar.TypeSymlink:
				if link = h.Linkname; link == "" || strings.ContainsAny(link, "\n\x00") {
					return fmt.Errorf("%q links to %q", name, link)
				}
			case tar.TypeLink:
				if link, err = clean(h.Linkname); err != nil {
					return err
				}
				if kind[link] != tar.TypeReg {
					return fmt.Errorf("%q is a hard link to %q, which is not an earlier file", name, link)
				}
			default:
				return fmt.Errorf("%q is of a type (%q) that is not taken", name, h.Typeflag)
			}
			if put != nil {
				if err := put(h, name, link, body); err != nil {
					return err
				}
			}
			kind[name] = h.Typeflag
			switch h.Typeflag {
			case tar.TypeReg:
				// what put left unread; the whole file has to pass through the hash
				if _, err := io.Copy(io.Discard, body); err != nil {
					return err
				}
				rows["./"+name] = hex.EncodeToString(file.Sum(nil)) + "  " + name
			case tar.TypeSymlink:
				rows["./"+name] = "l  " + name + "  " + link
			case tar.TypeLink:
				kind[name] = tar.TypeReg
				rows["./"+name] = rows["./"+link][:64] + "  " + name
			}
		}
		_, err = io.Copy(io.Discard, z) // the padding after the last entry, and the gzip checksum
		return err
	}()
	if err != nil {
		return "", fmt.Errorf("the staged tarball: %w", err)
	}
	names := make([]string, 0, len(rows))
	for n := range rows {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		b.WriteString(rows[n] + "\n")
	}
	return b.String(), nil
}

// clean is a tarball name without its "./" and a folder's last slash. Anything that would have to be
// interpreted (an absolute name, "..", an empty part) is refused rather than tidied.
func clean(name string) (string, error) {
	n := strings.TrimSuffix(name, "/")
	if n != "." {
		n = strings.TrimPrefix(n, "./")
	}
	if n == "" || path.IsAbs(name) || path.Clean(n) != n || n == ".." || strings.HasPrefix(n, "../") || strings.ContainsAny(n, "\n\x00") {
		return "", fmt.Errorf("the name %q is not taken", name)
	}
	return n, nil
}

// unpack writes the tree into dir, which must be an empty folder.
func unpack(tarball []byte, dir string) error {
	if have, err := os.ReadDir(dir); err != nil || len(have) != 0 {
		return fmt.Errorf("%s is not an empty folder", dir)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	owner := os.Geteuid() == 0 // only root can give files away; the host tests are not root
	type stamp struct {
		name string
		at   time.Time
	}
	var dirs []stamp
	_, err = walk(tarball, func(h *tar.Header, name, link string, r io.Reader) error {
		switch h.Typeflag {
		case tar.TypeSymlink:
			if err := root.Symlink(link, name); err != nil {
				return err
			}
			if owner {
				return root.Lchown(name, h.Uid, h.Gid)
			}
			return nil
		case tar.TypeLink:
			return root.Link(link, name)
		case tar.TypeDir:
			if name != "." {
				if err := root.Mkdir(name, 0o700); err != nil {
					return err
				}
			}
			dirs = append(dirs, stamp{name, h.ModTime})
		case tar.TypeReg:
			w, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(w, r)
			if err = errors.Join(err, w.Close()); err != nil {
				return err
			}
		}
		if owner {
			if err := root.Chown(name, h.Uid, h.Gid); err != nil {
				return err
			}
		}
		// after the owner: a change of owner clears setuid
		if err := root.Chmod(name, h.FileInfo().Mode()&(os.ModePerm|os.ModeSetuid|os.ModeSetgid|os.ModeSticky)); err != nil {
			return err
		}
		if h.Typeflag == tar.TypeReg {
			return root.Chtimes(name, h.ModTime, h.ModTime)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- { // last: writing into a folder changes its time
		if err := root.Chtimes(dirs[i].name, dirs[i].at, dirs[i].at); err != nil {
			return err
		}
	}
	return nil
}
