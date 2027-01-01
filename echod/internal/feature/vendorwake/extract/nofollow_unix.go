//go:build !js

package extract

import "syscall"

// oNoFollow refuses a symlink where a staged file is created.
const oNoFollow = syscall.O_NOFOLLOW
