package extract

import (
	"bytes"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	brotlidec "github.com/HuskerMinion/techo5/echod/third_party/brotlidec"
	"github.com/andybalholm/brotli"
)

// The decoder kept in third_party/brotlidec is upstream's, file for file, at the version go.mod names;
// block_length.go is a piece of upstream's brotli_bit_stream.go.
func TestBrotliDecMatchesUpstream(t *testing.T) {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/andybalholm/brotli").Output()
	up := strings.TrimSpace(string(out))
	if err != nil || up == "" {
		t.Skipf("upstream's source is not at hand: %v", err)
	}
	ours := filepath.Join("..", "..", "..", "..", "third_party", "brotlidec")
	files, err := filepath.Glob(filepath.Join(ours, "*.go"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no Go files in %s (%v)", ours, err)
	}
	for _, f := range append(files, filepath.Join(ours, "LICENSE")) {
		a, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		// A Windows checkout may have CRLF line endings.
		a = bytes.ReplaceAll(a, []byte("\r\n"), []byte("\n"))
		if filepath.Base(f) == "block_length.go" {
			whole, err := os.ReadFile(filepath.Join(up, "brotli_bit_stream.go"))
			if err != nil {
				t.Fatal(err)
			}
			piece, ok := bytes.CutPrefix(a, []byte("package brotli\n\n"))
			if !ok || len(piece) < 500 || !bytes.Contains(whole, piece) {
				t.Error("block_length.go is not a piece of upstream's brotli_bit_stream.go")
			}
			continue
		}
		b, err := os.ReadFile(filepath.Join(up, filepath.Base(f)))
		if err != nil {
			t.Errorf("%s is not one of upstream's files: %v", filepath.Base(f), err)
			continue
		}
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs from upstream's", filepath.Base(f))
		}
	}
}

// Good, cut short and damaged streams give the same bytes and the same error text from both decoders.
func TestBrotliDecReadsAsUpstream(t *testing.T) {
	read := func(r io.Reader) (string, string) {
		b, err := io.ReadAll(io.LimitReader(r, 4<<20))
		if err != nil {
			return string(b), err.Error()
		}
		return string(b), ""
	}
	rng := rand.New(rand.NewSource(1))
	noise := make([]byte, 100_000)
	rng.Read(noise)
	text := []byte(strings.Repeat("The quick brown fox jumps over the lazy dog, and the government of the people. ", 2000))
	for _, raw := range [][]byte{nil, []byte("a"), text, noise, append(append([]byte{}, text...), noise...)} {
		for _, level := range []int{0, 1, 5, 11} {
			var buf bytes.Buffer
			w := brotli.NewWriterLevel(&buf, level)
			if _, err := w.Write(raw); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			if got, e := read(brotlidec.NewReader(bytes.NewReader(buf.Bytes()))); got != string(raw) || e != "" {
				t.Fatalf("%d bytes at level %d: got %d bytes, error %q", len(raw), level, len(got), e)
			}
			for i := range 20 {
				bad := bytes.Clone(buf.Bytes())
				if i%2 == 0 {
					bad = bad[:rng.Intn(len(bad))]
				} else {
					bad[rng.Intn(len(bad))] ^= byte(1 + rng.Intn(255))
				}
				got, e := read(brotlidec.NewReader(bytes.NewReader(bad)))
				want, we := read(brotli.NewReader(bytes.NewReader(bad)))
				if got != want || e != we {
					t.Fatalf("%d bytes at level %d, damaged: %d bytes, error %q; upstream %d bytes, error %q", len(raw), level, len(got), e, len(want), we)
				}
			}
		}
	}
}
