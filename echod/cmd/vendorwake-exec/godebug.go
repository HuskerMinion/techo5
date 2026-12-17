// The Go runtime (1.25 and later) names each new memory mapping with
// prctl(PR_SET_VMA, PR_SET_VMA_ANON_NAME). The extract child's seccomp filter
// has no prctl, and on a 4.9 kernel that accepts the call (the Android kernels
// on the MT8163 Shows and the Spot do) a denied call kills only the thread
// making it: the first time the heap grows after confinement, that thread dies
// holding the heap lock and the whole child freezes, asking for nothing more
// and sending no keepalives, until the parent gives up after 60 s (#866, Echo
// Show 5 1st gen, 2026-12-17). Naming mappings is only a debugging aid, so it
// is off in this binary. TestRuntimeSettingsForTheFilter checks it stays off.

//go:debug decoratemappings=0

// The runtime (1.25 and later) can also re-read the container CPU limit about once a second from sysmon,
// with pread64 on a cgroup file it opened at start, wherever a cgroup CPU controller is mounted, and the
// extract child's filter has no pread64. The child already sets GOMAXPROCS itself before confinement
// (extract_linux.go), which stops those re-reads; this keeps them off even if that call moves or goes.
// TestRuntimeSettingsForTheFilter checks it stays off.
//go:debug updatemaxprocs=0

package main
