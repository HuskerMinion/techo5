package streaming

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/ownca"
)

// The receivers are started with the daemon's environment less the owner's certificate authority: its
// folder is not in the SSL_CERT_DIR they see, whether or not they are given variables of their own, and
// the folders before it are.
func TestTheReceiversDoNotTrustTheOwnersAuthority(t *testing.T) {
	t.Setenv("SSL_CERT_DIR", strings.Join([]string{"/system/etc/security/cacerts", ownca.Dir}, string(filepath.ListSeparator)))
	for name, env := range map[string][]string{"none of its own": nil, "one of its own": {"TECHO5_TEST=1"}} {
		var out bytes.Buffer
		p := program{name: "env", path: "/bin/sh", args: []string{"-c", `echo "$SSL_CERT_DIR"`}, stdout: &out, env: env}
		if err := runProgram(context.Background(), p); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := strings.TrimSpace(out.String()); got != "/system/etc/security/cacerts" {
			t.Errorf("with %s, SSL_CERT_DIR is %q, want the platform's store without %s", name, got, ownca.Dir)
		}
	}
}
