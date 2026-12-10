package media

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/tlsskip"
)

// The diagnostics switch "Skip certificate checks" reaches the streams the device plays itself, as it
// does everything that goes through the default transport (#953): a server with a self-signed
// certificate fails with the switch off, plays with it on, and fails again once it is off, even though
// a connection to it was opened while it was on.
func TestStreamClientFollowsSkipCertificateChecks(t *testing.T) {
	t.Cleanup(func() { tlsskip.Set(false) })
	tlsskip.Set(false)

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "RIFF")
	}))
	defer srv.Close()

	get := func() error {
		resp, err := streamClient.Get(srv.URL + "/api/esphome/ffmpeg_proxy/x.wav")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, err = io.ReadAll(resp.Body)
		return err
	}

	if err := get(); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("switch off: want a certificate error, got %v", err)
	}
	tlsskip.Set(true)
	if err := get(); err != nil {
		t.Fatalf("switch on: %v", err)
	}
	tlsskip.Set(false)
	if err := get(); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Fatalf("switch off again: want a certificate error, got %v", err)
	}
}
