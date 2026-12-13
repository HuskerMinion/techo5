//go:build linux && arm

package vendorwake

import (
	"testing"

	"golang.org/x/sys/unix"
)

// TestARMSyscallNumbersMatchUnix verifies on GOARCH=arm that every hard-coded
// ARM EABI syscall number in seccomp_linux.go matches golang.org/x/sys/unix.
func TestARMSyscallNumbersMatchUnix(t *testing.T) {
	checks := []struct {
		name string
		got  uint32
		want uint32
	}{
		{"mount", armSysMount, unix.SYS_MOUNT},
		{"setuid", armSysSetuid, unix.SYS_SETUID},
		{"ptrace", armSysPtrace, unix.SYS_PTRACE},
		{"setgid", armSysSetgid, unix.SYS_SETGID},
		{"acct", armSysAcct, unix.SYS_ACCT},
		{"umount2", armSysUmount2, unix.SYS_UMOUNT2},
		{"ioctl", armSysIoctl, unix.SYS_IOCTL},
		{"chroot", armSysChroot, unix.SYS_CHROOT},
		{"setreuid", armSysSetreuid, unix.SYS_SETREUID},
		{"setregid", armSysSetregid, unix.SYS_SETREGID},
		{"setgroups", armSysSetgroups, unix.SYS_SETGROUPS},
		{"swapon", armSysSwapon, unix.SYS_SWAPON},
		{"reboot", armSysReboot, unix.SYS_REBOOT},
		{"swapoff", armSysSwapoff, unix.SYS_SWAPOFF},
		{"clone", armSysClone, unix.SYS_CLONE},
		{"init_module", armSysInitModule, unix.SYS_INIT_MODULE},
		{"delete_module", armSysDeleteModule, unix.SYS_DELETE_MODULE},
		{"setresuid", armSysSetresuid, unix.SYS_SETRESUID},
		{"setresgid", armSysSetresgid, unix.SYS_SETRESGID},
		{"capset", armSysCapset, unix.SYS_CAPSET},
		{"setreuid32", armSysSetreuid32, unix.SYS_SETREUID32},
		{"setregid32", armSysSetregid32, unix.SYS_SETREGID32},
		{"setgroups32", armSysSetgroups32, unix.SYS_SETGROUPS32},
		{"setresuid32", armSysSetresuid32, unix.SYS_SETRESUID32},
		{"setresgid32", armSysSetresgid32, unix.SYS_SETRESGID32},
		{"setuid32", armSysSetuid32, unix.SYS_SETUID32},
		{"setgid32", armSysSetgid32, unix.SYS_SETGID32},
		{"pivot_root", armSysPivotRoot, unix.SYS_PIVOT_ROOT},
		{"socket", armSysSocket, unix.SYS_SOCKET},
		{"bind", armSysBind, unix.SYS_BIND},
		{"connect", armSysConnect, unix.SYS_CONNECT},
		{"listen", armSysListen, unix.SYS_LISTEN},
		{"accept", armSysAccept, unix.SYS_ACCEPT},
		{"socketpair", armSysSocketpair, unix.SYS_SOCKETPAIR},
		{"sendto", armSysSendto, unix.SYS_SENDTO},
		{"recvfrom", armSysRecvfrom, unix.SYS_RECVFROM},
		{"sendmsg", armSysSendmsg, unix.SYS_SENDMSG},
		{"recvmsg", armSysRecvmsg, unix.SYS_RECVMSG},
		{"add_key", armSysAddKey, unix.SYS_ADD_KEY},
		{"request_key", armSysRequestKey, unix.SYS_REQUEST_KEY},
		{"keyctl", armSysKeyctl, unix.SYS_KEYCTL},
		{"unshare", armSysUnshare, unix.SYS_UNSHARE},
		{"kexec_load", armSysKexecLoad, unix.SYS_KEXEC_LOAD},
		{"perf_event_open", armSysPerfEventOpen, unix.SYS_PERF_EVENT_OPEN},
		{"accept4", armSysAccept4, unix.SYS_ACCEPT4},
		{"name_to_handle_at", armSysNameToHandleAt, unix.SYS_NAME_TO_HANDLE_AT},
		{"open_by_handle_at", armSysOpenByHandleAt, unix.SYS_OPEN_BY_HANDLE_AT},
		{"sendmmsg", armSysSendmmsg, unix.SYS_SENDMMSG},
		{"setns", armSysSetns, unix.SYS_SETNS},
		{"process_vm_readv", armSysProcessVMReadv, unix.SYS_PROCESS_VM_READV},
		{"process_vm_writev", armSysProcessVMWritev, unix.SYS_PROCESS_VM_WRITEV},
		{"finit_module", armSysFinitModule, unix.SYS_FINIT_MODULE},
		{"bpf", armSysBPF, unix.SYS_BPF},
		{"clone3", armSysClone3, unix.SYS_CLONE3},
	}

	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("%s: constant %d != unix.SYS %d", tc.name, tc.got, tc.want)
		}
	}
}
