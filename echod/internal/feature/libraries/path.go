package libraries

import (
	"context"
	"path"
	"strings"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// maxSymlinkHops caps how many symbolic links one path walk follows before refusing the path, so a
// loop on a share cannot spin forever.
const maxSymlinkHops = 16

var errPathEscapes = addonapi.Errorf(addonapi.CodeBadRequest, "the path leaves the library folder")

// cleanFolder normalizes a folder configured by the owner inside a share or library: relative,
// "/"-separated, with no leading or trailing slash, no control characters, and no ".." segments.
// Backslashes are accepted and turned into slashes so Windows-style subpaths work as typed.
func cleanFolder(raw string) (string, error) {
	if len(raw) > addonapi.MaxLibraryPath {
		return "", addonapi.Errorf(addonapi.CodeBadRequest, "the folder path is too long")
	}
	for _, r := range raw {
		if r < 0x20 || r == 0x7f {
			return "", addonapi.Errorf(addonapi.CodeBadRequest, "the folder path holds a control character")
		}
	}
	s := strings.ReplaceAll(raw, "\\", "/")
	s = strings.Trim(s, "/")
	if s == "" {
		return "", nil
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", errPathEscapes
		}
	}
	cleaned := path.Clean(s)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", errPathEscapes
	}
	return cleaned, nil
}

// cleanRelPath checks and cleans a path asked for by an add-on: relative to the add-on's assigned
// folder, "/"-separated, never absolute, never using backslashes, never holding control characters,
// and never holding "..". Empty and "." both name the assigned folder itself ("").
func cleanRelPath(raw string) (string, error) {
	if len(raw) > addonapi.MaxLibraryPath {
		return "", addonapi.Errorf(addonapi.CodeBadRequest, "the path is too long")
	}
	if raw == "" {
		return "", nil
	}
	if strings.HasPrefix(raw, "/") {
		return "", errPathEscapes
	}
	for _, r := range raw {
		if r == '\\' {
			return "", errPathEscapes
		}
		if r < 0x20 || r == 0x7f {
			return "", addonapi.Errorf(addonapi.CodeBadRequest, "the path holds a control character")
		}
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == ".." {
			return "", errPathEscapes
		}
		if strings.HasPrefix(seg, ".") && seg != "." {
			// List never shows dot files (recycle bins, .git, .env), so they are not there to open.
			return "", serve.ErrLibraryNotFound
		}
	}
	cleaned := path.Clean(raw)
	if cleaned == "." {
		return "", nil
	}
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", errPathEscapes
	}
	return cleaned, nil
}

// joinRel joins non-empty "/"-separated relative path segments.
func joinRel(parts ...string) string {
	var kept []string
	for _, p := range parts {
		if p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "/")
}

// parentRel is p's parent as a clean relative path, or "" at the share root.
func parentRel(p string) string {
	if p == "" {
		return ""
	}
	d := path.Dir(p)
	if d == "." {
		return ""
	}
	return d
}

// withinRoot reports whether the clean relative path p is root or sits under root.
func withinRoot(root, p string) bool {
	if p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") {
		return false
	}
	if root == "" {
		return true
	}
	return p == root || strings.HasPrefix(p, root+"/")
}

// hasDrivePrefix reports whether a symlink target starts with a Windows drive letter ("C:...").
func hasDrivePrefix(p string) bool {
	if len(p) < 2 || p[1] != ':' {
		return false
	}
	c := p[0]
	return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
}

// checkLinks walks every component of rel under root on sh and refuses any symbolic link that leads
// outside root (an absolute target, a drive-prefixed target, or a relative target stepping above
// root) or loops past maxSymlinkHops. It returns the canonical resolved path within root.
func checkLinks(ctx context.Context, sh Share, root, rel string) (string, error) {
	if rel == "" {
		return root, nil
	}
	lr, ok := sh.(linkResolver)
	if !ok {
		full := joinRel(root, rel)
		if !withinRoot(root, full) {
			return "", errPathEscapes
		}
		return full, nil
	}
	cur := root
	remaining := strings.Split(rel, "/")
	hops := 0
	for len(remaining) > 0 {
		seg := remaining[0]
		remaining = remaining[1:]
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if cur == root || !withinRoot(root, cur) {
				return "", errPathEscapes
			}
			parent := parentRel(cur)
			if !withinRoot(root, parent) {
				return "", errPathEscapes
			}
			cur = parent
			continue
		}
		next := joinRel(cur, seg)
		if !withinRoot(root, next) {
			return "", errPathEscapes
		}
		info, err := lr.Lstat(ctx, next)
		if err != nil {
			return "", err
		}
		if !info.Symlink {
			cur = next
			continue
		}
		hops++
		if hops > maxSymlinkHops {
			return "", addonapi.Errorf(addonapi.CodeBadRequest, "the path follows too many symbolic links")
		}
		target, err := lr.Readlink(ctx, next)
		if err != nil {
			return "", errPathEscapes
		}
		target = strings.ReplaceAll(target, "\\", "/")
		if target == "" || strings.HasPrefix(target, "/") || hasDrivePrefix(target) {
			return "", errPathEscapes
		}
		parts := strings.Split(target, "/")
		remaining = append(parts, remaining...)
	}
	if !withinRoot(root, cur) {
		return "", errPathEscapes
	}
	return cur, nil
}
