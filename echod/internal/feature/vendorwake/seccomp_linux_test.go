//go:build linux

package vendorwake

import (
	"encoding/binary"
	"testing"

	"golang.org/x/sys/unix"
)

// seccompData mirrors Linux's struct seccomp_data in little-endian layout so
// the test BPF interpreter evaluates the exact offsets the kernel reads.
type seccompData struct {
	nr   uint32
	arch uint32
	ip   uint64
	args [6]uint64
}

func (d seccompData) bytes() [64]byte {
	var b [64]byte
	binary.LittleEndian.PutUint32(b[0:4], d.nr)
	binary.LittleEndian.PutUint32(b[4:8], d.arch)
	binary.LittleEndian.PutUint64(b[8:16], d.ip)
	for i, a := range d.args {
		off := 16 + i*8
		binary.LittleEndian.PutUint64(b[off:off+8], a)
	}
	return b
}

// evalClassicBPF executes the classic BPF instructions used by buildSeccompFilter
// against a serialized struct seccomp_data buffer.
func evalClassicBPF(t *testing.T, prog []unix.SockFilter, data [64]byte) uint32 {
	t.Helper()
	var acc uint32
	for pc := 0; pc < len(prog); {
		ins := prog[pc]
		switch ins.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			if int(ins.K)+4 > len(data) {
				t.Fatalf("BPF pc=%d: out-of-bounds load at offset %d", pc, ins.K)
			}
			acc = binary.LittleEndian.Uint32(data[ins.K : ins.K+4])
			pc++
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			if acc == ins.K {
				pc += 1 + int(ins.Jt)
			} else {
				pc += 1 + int(ins.Jf)
			}
		case unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			if (acc & ins.K) != 0 {
				pc += 1 + int(ins.Jt)
			} else {
				pc += 1 + int(ins.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return ins.K
		default:
			t.Fatalf("BPF pc=%d: unsupported opcode 0x%x", pc, ins.Code)
		}
	}
	t.Fatalf("BPF program fell off end without RET")
	return 0
}

func TestARMSyscallNumbersPinned(t *testing.T) {
	pinned := []struct {
		name string
		got  uint32
		want uint32
	}{
		{"mount", armSysMount, 21},
		{"setuid", armSysSetuid, 23},
		{"ptrace", armSysPtrace, 26},
		{"setgid", armSysSetgid, 46},
		{"acct", armSysAcct, 51},
		{"umount2", armSysUmount2, 52},
		{"ioctl", armSysIoctl, 54},
		{"chroot", armSysChroot, 61},
		{"setreuid", armSysSetreuid, 70},
		{"setregid", armSysSetregid, 71},
		{"setgroups", armSysSetgroups, 81},
		{"swapon", armSysSwapon, 87},
		{"reboot", armSysReboot, 88},
		{"swapoff", armSysSwapoff, 115},
		{"clone", armSysClone, 120},
		{"init_module", armSysInitModule, 128},
		{"delete_module", armSysDeleteModule, 129},
		{"setresuid", armSysSetresuid, 164},
		{"setresgid", armSysSetresgid, 170},
		{"capset", armSysCapset, 185},
		{"setreuid32", armSysSetreuid32, 203},
		{"setregid32", armSysSetregid32, 204},
		{"setgroups32", armSysSetgroups32, 206},
		{"setresuid32", armSysSetresuid32, 208},
		{"setresgid32", armSysSetresgid32, 210},
		{"setuid32", armSysSetuid32, 213},
		{"setgid32", armSysSetgid32, 214},
		{"pivot_root", armSysPivotRoot, 218},
		{"socket", armSysSocket, 281},
		{"bind", armSysBind, 282},
		{"connect", armSysConnect, 283},
		{"listen", armSysListen, 284},
		{"accept", armSysAccept, 285},
		{"socketpair", armSysSocketpair, 288},
		{"sendto", armSysSendto, 290},
		{"recvfrom", armSysRecvfrom, 292},
		{"sendmsg", armSysSendmsg, 296},
		{"recvmsg", armSysRecvmsg, 297},
		{"add_key", armSysAddKey, 309},
		{"request_key", armSysRequestKey, 310},
		{"keyctl", armSysKeyctl, 311},
		{"unshare", armSysUnshare, 337},
		{"kexec_load", armSysKexecLoad, 347},
		{"perf_event_open", armSysPerfEventOpen, 364},
		{"accept4", armSysAccept4, 366},
		{"name_to_handle_at", armSysNameToHandleAt, 370},
		{"open_by_handle_at", armSysOpenByHandleAt, 371},
		{"sendmmsg", armSysSendmmsg, 374},
		{"setns", armSysSetns, 375},
		{"process_vm_readv", armSysProcessVMReadv, 376},
		{"process_vm_writev", armSysProcessVMWritev, 377},
		{"finit_module", armSysFinitModule, 379},
		{"bpf", armSysBPF, 386},
		{"clone3", armSysClone3, 435},
	}

	for _, tc := range pinned {
		if tc.got != tc.want {
			t.Errorf("ARM EABI %s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}

func TestSeccompFilterBehavior(t *testing.T) {
	prog := buildSeccompFilter()
	wantEPERM := seccompRetErrno | uint32(unix.EPERM)

	// 1. Wrong architecture must return SECCOMP_RET_KILL even for benign syscalls.
	for _, tc := range []struct {
		name string
		arch uint32
	}{
		{"x86_64", 0xc000003e},
		{"aarch64", 0xc00000b7},
		{"zero", 0},
	} {
		t.Run("wrong_arch_"+tc.name, func(t *testing.T) {
			got := evalClassicBPF(t, prog, seccompData{nr: 3, arch: tc.arch}.bytes())
			if got != seccompRetKill {
				t.Fatalf("arch 0x%x returned 0x%x, want KILL (0x%x)", tc.arch, got, seccompRetKill)
			}
		})
	}

	// 2. Every syscall in armDeniedSyscalls must return SECCOMP_RET_ERRNO|EPERM.
	for _, sc := range armDeniedSyscalls {
		t.Run("deny_"+sc.name, func(t *testing.T) {
			got := evalClassicBPF(t, prog, seccompData{nr: sc.nr, arch: auditArchARM}.bytes())
			if got != wantEPERM {
				t.Fatalf("syscall %s (%d) returned 0x%x, want ERRNO|EPERM (0x%x)", sc.name, sc.nr, got, wantEPERM)
			}
		})
	}

	// 3. clone with any CLONE_NEW* flag must return EPERM; plain thread/fork clone must ALLOW.
	cloneNewFlags := []struct {
		name string
		flag uint64
	}{
		{"CLONE_NEWNS", unix.CLONE_NEWNS},
		{"CLONE_NEWCGROUP", unix.CLONE_NEWCGROUP},
		{"CLONE_NEWUTS", unix.CLONE_NEWUTS},
		{"CLONE_NEWIPC", unix.CLONE_NEWIPC},
		{"CLONE_NEWUSER", unix.CLONE_NEWUSER},
		{"CLONE_NEWPID", unix.CLONE_NEWPID},
		{"CLONE_NEWNET", unix.CLONE_NEWNET},
	}
	for _, tc := range cloneNewFlags {
		t.Run("clone_"+tc.name, func(t *testing.T) {
			d := seccompData{
				nr:   armSysClone,
				arch: auditArchARM,
				args: [6]uint64{unix.CLONE_VM | tc.flag},
			}
			got := evalClassicBPF(t, prog, d.bytes())
			if got != wantEPERM {
				t.Fatalf("clone(%s) returned 0x%x, want ERRNO|EPERM (0x%x)", tc.name, got, wantEPERM)
			}
		})
	}

	t.Run("plain_clone_thread", func(t *testing.T) {
		threadFlags := uint64(unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND | unix.CLONE_THREAD)
		d := seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{threadFlags}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("plain thread clone returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
		}
	})

	t.Run("plain_clone_sigchld", func(t *testing.T) {
		d := seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{uint64(unix.SIGCHLD)}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("clone(SIGCHLD) returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
		}
	})

	// 4. ioctl with TIOCSTI must return EPERM; benign ioctl must ALLOW.
	t.Run("ioctl_TIOCSTI", func(t *testing.T) {
		d := seccompData{nr: armSysIoctl, arch: auditArchARM, args: [6]uint64{0, uint64(unix.TIOCSTI)}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
			t.Fatalf("ioctl(TIOCSTI) returned 0x%x, want ERRNO|EPERM (0x%x)", got, wantEPERM)
		}
	})

	t.Run("ioctl_TCGETS", func(t *testing.T) {
		d := seccompData{nr: armSysIoctl, arch: auditArchARM, args: [6]uint64{0, uint64(unix.TCGETS)}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("ioctl(TCGETS) returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
		}
	})

	// 5. Benign runtime syscalls must ALLOW.
	for _, tc := range []struct {
		name string
		nr   uint32
	}{
		{"read", 3},
		{"write", 4},
		{"close", 6},
		{"execve", 11},
		{"mmap2", 192},
		{"futex", 240},
		{"exit_group", 248},
		{"openat", 322},
	} {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			got := evalClassicBPF(t, prog, seccompData{nr: tc.nr, arch: auditArchARM}.bytes())
			if got != seccompRetAllow {
				t.Fatalf("syscall %s (%d) returned 0x%x, want ALLOW (0x%x)", tc.name, tc.nr, got, seccompRetAllow)
			}
		})
	}
}
