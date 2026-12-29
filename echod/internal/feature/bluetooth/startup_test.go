package bluetooth

import (
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func TestControllerStartup(t *testing.T) {
	for _, tc := range []struct {
		name, board string
		ready       time.Duration
		want        time.Duration
	}{
		{"other board", "cannoli", -1, 0},
		{"daemon restart", "churro", 0, 0},
		{"cold boot", "churro", 6 * time.Second, 6 * time.Second},
		{"missing marker", "churro", -1, 60 * time.Second},
		{"cold boot, Echo Plus 2nd gen", "lidar", 6 * time.Second, 6 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bt-settled")
			synctest.Test(t, func(t *testing.T) {
				mark := func() {
					if err := os.WriteFile(path, nil, 0600); err != nil {
						t.Error(err)
					}
				}
				if tc.ready == 0 {
					mark()
				}
				start := time.Now()
				done := make(chan struct{})
				go func() { waitForController(tc.board, path); close(done) }()
				synctest.Wait()
				if tc.ready > 0 {
					time.Sleep(tc.ready - time.Millisecond)
					select {
					case <-done:
						t.Fatal("scan released before controller settled")
					default:
					}
					mark()
				}
				<-done
				if got := time.Since(start); got != tc.want {
					t.Fatalf("waited %v, want %v", got, tc.want)
				}
			})
		})
	}
}
