package phone

import (
	"net"
	"testing"

	"github.com/emiago/diago/media"
	"github.com/pion/rtcp"
)

// A call whose media changes, at the answer after early media or with a refresh, goes on sending RTCP
// reports: some providers hang up on one that stops. The reports before the change are stopped by expiring
// the connection's deadlines, which the ones after it then failed on (#1405).
func TestReportsGoOnAfterAMediaUpdate(t *testing.T) {
	sess, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	far, err := media.NewMediaSession(net.IPv4(127, 0, 0, 1), 0)
	if err != nil {
		t.Fatal(err)
	}
	defer far.Close()
	if err := sess.RemoteSDP(far.LocalSDP()); err != nil {
		t.Fatal(err)
	}

	before := media.NewRTPSession(sess)
	if err := before.MonitorBackground(); err != nil {
		t.Fatal(err)
	}
	updated := sess.Fork()
	if err := updated.RemoteSDP(far.LocalSDP()); err != nil {
		t.Fatal(err)
	}
	after := before.Fork(updated)
	if err := before.MonitorClose(); err != nil {
		t.Fatal(err)
	}
	if err := after.MonitorBackground(); err != nil {
		t.Fatal(err)
	}
	defer after.MonitorClose()
	if err := updated.WriteRTCP(&rtcp.ReceiverReport{SSRC: 1}); err != nil {
		t.Errorf("a report after the update: %v", err)
	}
}
