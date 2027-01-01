package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// The 6.18 image is read straight into its volume, not through download, and says the update source is
// out of reach the same way: refused, gone, or cut halfway. Without a source it stays a plain failure, and
// a refusal still counts as nothing written.
func TestSourceImageFailureIsErrSource(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cut" {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte("short"))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	was := source
	t.Cleanup(func() { source = was })

	for _, set := range []bool{true, false} {
		source = func() string {
			if set {
				return srv.URL + "/"
			}
			return ""
		}
		_, err := rangeBody(context.Background(), Binary{URL: srv.URL + "/missing", Size: 100}, 0)
		var nothing unwrittenError
		if err == nil || errors.Is(err, ErrSource) != set || !errors.As(err, &nothing) {
			t.Errorf("a missing file, source %v: %v", set, err)
		}
		body, err := rangeBody(context.Background(), Binary{URL: srv.URL + "/cut", Size: 100}, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.ReadAll(body)
		body.Close()
		if err == nil || errors.Is(err, ErrSource) != set {
			t.Errorf("cut halfway, source %v: %v", set, err)
		}
	}
}
