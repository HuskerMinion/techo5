#ifndef SERVER_H
#define SERVER_H
#include "vdec.h"
/* PROTOCOL.md on fd 3. Returns the exit status. use_seccomp 0 is for host runs under qemu-user. */
int vd_server(struct vd_loader *ld, int use_seccomp, int trap);
extern int vd_stage_copy;
int vd_seccomp_selftest(void);
#endif
