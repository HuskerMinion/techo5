//go:build linux

package vendorwake

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// auditArchARM is AUDIT_ARCH_ARM from linux/audit.h: EM_ARM (40) | __AUDIT_ARCH_LE (0x40000000).
	// The helper binary is always 32-bit ARM EABI, even on the 64-bit kernels of Dot 3 and Input.
	auditArchARM uint32 = 0x40000028

	seccompDataNrOff   uint32 = 0  // offsetof(struct seccomp_data, nr)
	seccompDataArchOff uint32 = 4  // offsetof(struct seccomp_data, arch)
	seccompDataArg0Lo  uint32 = 16 // offsetof(struct seccomp_data, args[0]) on little-endian ARM
	seccompDataArg1Lo  uint32 = 24 // offsetof(struct seccomp_data, args[1]) on little-endian ARM

	// SECCOMP_RET_KILL (0x00000000) is supported on every Linux kernel since 3.5,
	// including the 3.18/4.4/4.9 Amazon kernels that predate SECCOMP_RET_KILL_PROCESS.
	seccompRetKill  uint32 = 0x00000000
	seccompRetErrno uint32 = 0x00050000
	seccompRetAllow uint32 = 0x7fff0000

	// cloneNewMask covers every CLONE_NEW* namespace flag valid in clone(2):
	// CLONE_NEWNS (0x20000), CLONE_NEWCGROUP (0x2000000), CLONE_NEWUTS (0x4000000),
	// CLONE_NEWIPC (0x8000000), CLONE_NEWUSER (0x10000000), CLONE_NEWPID (0x20000000),
	// CLONE_NEWNET (0x40000000).
	cloneNewMask uint32 = 0x7e020000
)

// ARM EABI syscall numbers (arch/arm/tools/syscall.tbl). Kept as explicit
// constants so the filter always targets the 32-bit ARM helper even when unit
// tests run on an amd64 or arm64 host; seccomp_arm_test.go pins every number
// against golang.org/x/sys/unix when GOARCH=arm.
const (
	armSysMount           uint32 = 21
	armSysSetuid          uint32 = 23
	armSysPtrace          uint32 = 26
	armSysSetgid          uint32 = 46
	armSysAcct            uint32 = 51
	armSysUmount2         uint32 = 52
	armSysIoctl           uint32 = 54
	armSysChroot          uint32 = 61
	armSysSetreuid        uint32 = 70
	armSysSetregid        uint32 = 71
	armSysSetgroups       uint32 = 81
	armSysSwapon          uint32 = 87
	armSysReboot          uint32 = 88
	armSysSwapoff         uint32 = 115
	armSysClone           uint32 = 120
	armSysInitModule      uint32 = 128
	armSysDeleteModule    uint32 = 129
	armSysSetresuid       uint32 = 164
	armSysSetresgid       uint32 = 170
	armSysCapset          uint32 = 185
	armSysSetreuid32      uint32 = 203
	armSysSetregid32      uint32 = 204
	armSysSetgroups32     uint32 = 206
	armSysSetresuid32     uint32 = 208
	armSysSetresgid32     uint32 = 210
	armSysSetuid32        uint32 = 213
	armSysSetgid32        uint32 = 214
	armSysPivotRoot       uint32 = 218
	armSysSocket          uint32 = 281
	armSysBind            uint32 = 282
	armSysConnect         uint32 = 283
	armSysListen          uint32 = 284
	armSysAccept          uint32 = 285
	armSysSocketpair      uint32 = 288
	armSysSendto          uint32 = 290
	armSysRecvfrom        uint32 = 292
	armSysSendmsg         uint32 = 296
	armSysRecvmsg         uint32 = 297
	armSysAddKey          uint32 = 309
	armSysRequestKey      uint32 = 310
	armSysKeyctl          uint32 = 311
	armSysUnshare         uint32 = 337
	armSysKexecLoad       uint32 = 347
	armSysPerfEventOpen   uint32 = 364
	armSysAccept4         uint32 = 366
	armSysNameToHandleAt  uint32 = 370
	armSysOpenByHandleAt  uint32 = 371
	armSysSendmmsg        uint32 = 374
	armSysSetns           uint32 = 375
	armSysProcessVMReadv  uint32 = 376
	armSysProcessVMWritev uint32 = 377
	armSysFinitModule     uint32 = 379
	armSysBPF             uint32 = 386
	armSysClone3          uint32 = 435
)

type armSyscallEntry struct {
	name string
	nr   uint32
}

// armDeniedSyscalls is the unconditional deny list returning EPERM.
// clone3 is denied unconditionally because classic BPF cannot dereference its
// user-space struct clone_args pointer to check for CLONE_NEW* flags, and
// Android bionic uses clone rather than clone3.
var armDeniedSyscalls = []armSyscallEntry{
	{"socket", armSysSocket},
	{"socketpair", armSysSocketpair},
	{"connect", armSysConnect},
	{"bind", armSysBind},
	{"listen", armSysListen},
	{"accept", armSysAccept},
	{"accept4", armSysAccept4},
	{"sendto", armSysSendto},
	{"sendmsg", armSysSendmsg},
	{"sendmmsg", armSysSendmmsg},
	{"recvfrom", armSysRecvfrom},
	{"recvmsg", armSysRecvmsg},
	{"ptrace", armSysPtrace},
	{"mount", armSysMount},
	{"umount2", armSysUmount2},
	{"pivot_root", armSysPivotRoot},
	{"chroot", armSysChroot},
	{"unshare", armSysUnshare},
	{"setns", armSysSetns},
	{"init_module", armSysInitModule},
	{"finit_module", armSysFinitModule},
	{"delete_module", armSysDeleteModule},
	{"kexec_load", armSysKexecLoad},
	{"reboot", armSysReboot},
	{"swapon", armSysSwapon},
	{"swapoff", armSysSwapoff},
	{"acct", armSysAcct},
	{"keyctl", armSysKeyctl},
	{"add_key", armSysAddKey},
	{"request_key", armSysRequestKey},
	{"bpf", armSysBPF},
	{"perf_event_open", armSysPerfEventOpen},
	{"process_vm_readv", armSysProcessVMReadv},
	{"process_vm_writev", armSysProcessVMWritev},
	{"open_by_handle_at", armSysOpenByHandleAt},
	{"name_to_handle_at", armSysNameToHandleAt},
	{"setuid32", armSysSetuid32},
	{"setgid32", armSysSetgid32},
	{"setresuid32", armSysSetresuid32},
	{"setresgid32", armSysSetresgid32},
	{"setreuid32", armSysSetreuid32},
	{"setregid32", armSysSetregid32},
	{"setgroups32", armSysSetgroups32},
	{"setuid", armSysSetuid},
	{"setgid", armSysSetgid},
	{"setresuid", armSysSetresuid},
	{"setresgid", armSysSetresgid},
	{"setreuid", armSysSetreuid},
	{"setregid", armSysSetregid},
	{"setgroups", armSysSetgroups},
	{"capset", armSysCapset},
	{"clone3", armSysClone3},
}

// buildSeccompFilter returns the classic BPF seccomp program for the 32-bit ARM
// helper:
//  1. Require seccomp_data.arch == AUDIT_ARCH_ARM, else SECCOMP_RET_KILL.
//  2. Return SECCOMP_RET_ERRNO|EPERM for every syscall in armDeniedSyscalls.
//  3. For clone, return SECCOMP_RET_ERRNO|EPERM when any CLONE_NEW* flag is set.
//  4. For ioctl, return SECCOMP_RET_ERRNO|EPERM when the request is TIOCSTI.
//  5. Return SECCOMP_RET_ALLOW for everything else (including execve, which
//     runs once right after the filter is installed inside the read-only chroot
//     with NO_NEW_PRIVS).
func buildSeccompFilter() []unix.SockFilter {
	const (
		ldW    = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jmpEQ  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jmpSet = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		retK   = unix.BPF_RET | unix.BPF_K
	)

	nDenied := len(armDeniedSyscalls)
	// Layout:
	//   [0..2]          arch check + KILL
	//   [3]             load syscall nr
	//   [4..4+nDenied-1] unconditional deny checks -> jump to denyIdx
	//   [c+0..c+2]      clone CLONE_NEW* check -> denyIdx or allowIdx
	//   [c+3..c+5]      ioctl TIOCSTI check -> denyIdx or allowIdx
	//   [c+6]           RET ALLOW
	//   [c+7]           RET ERRNO|EPERM
	c := 4 + nDenied
	denyIdx := c + 7

	filter := make([]unix.SockFilter, 0, c+8)
	filter = append(filter,
		unix.SockFilter{Code: ldW, K: seccompDataArchOff},
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: auditArchARM},
		unix.SockFilter{Code: retK, K: seccompRetKill},
		unix.SockFilter{Code: ldW, K: seccompDataNrOff},
	)

	for i, sc := range armDeniedSyscalls {
		idx := 4 + i
		jumpToDeny := denyIdx - (idx + 1)
		filter = append(filter, unix.SockFilter{
			Code: jmpEQ,
			Jt:   uint8(jumpToDeny),
			Jf:   0,
			K:    sc.nr,
		})
	}

	// Conditional check for clone(flags, ...): deny when any CLONE_NEW* bit is set.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 2, K: armSysClone},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpSet, Jt: 4, Jf: 3, K: cloneNewMask},
	)

	// Conditional check for ioctl(fd, request, ...): deny TIOCSTI.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 2, K: armSysIoctl},
		unix.SockFilter{Code: ldW, K: seccompDataArg1Lo},
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: uint32(unix.TIOCSTI)},
	)

	// Terminal allow and deny returns.
	filter = append(filter,
		unix.SockFilter{Code: retK, K: seccompRetAllow},
		unix.SockFilter{Code: retK, K: seccompRetErrno | uint32(unix.EPERM)},
	)

	return filter
}

// installSeccompFilter attaches the BPF filter to the calling OS thread via
// prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER). PR_SET_NO_NEW_PRIVS must already
// be set on this thread.
func installSeccompFilter() error {
	filter := buildSeccompFilter()
	prog := unix.SockFprog{
		Len:    uint16(len(filter)),
		Filter: &filter[0],
	}
	err := unix.Prctl(
		unix.PR_SET_SECCOMP,
		unix.SECCOMP_MODE_FILTER,
		uintptr(unsafe.Pointer(&prog)),
		0,
		0,
	)
	runtime.KeepAlive(filter)
	if err != nil {
		return fmt.Errorf("prctl(PR_SET_SECCOMP): %w", err)
	}
	return nil
}
