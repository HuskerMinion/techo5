package extract

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"testing"
)

type zipTestEntry struct {
	name   string
	method uint16
	data   []byte
}

func zipTestBuild(t testing.TB, comment string, entries []zipTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if comment != "" {
		if err := zw.SetComment(comment); err != nil {
			t.Fatalf("SetComment: %v", err)
		}
	}
	for _, e := range entries {
		hdr := &zip.FileHeader{
			Name:   e.name,
			Method: e.method,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader %q: %v", e.name, err)
		}
		if _, err := w.Write(e.data); err != nil {
			t.Fatalf("Write %q: %v", e.name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip Close: %v", err)
	}
	return buf.Bytes()
}

func TestOpenZipAndEntries(t *testing.T) {
	entries := []zipTestEntry{
		{name: "META-INF/com/android/metadata", method: zip.Deflate, data: []byte("pre-device=cronos\n")},
		{name: "payload.bin", method: zip.Store, data: bytes.Repeat([]byte("CrAU"), 64)},
		{name: "empty.txt", method: zip.Store, data: nil},
	}

	for _, comment := range []string{"", "archive comment for slow EOCD scan"} {
		t.Run(fmt.Sprintf("comment=%d", len(comment)), func(t *testing.T) {
			raw := zipTestBuild(t, comment, entries)
			zr, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), DefaultLimits())
			if err != nil {
				t.Fatalf("OpenZip: %v", err)
			}

			for _, want := range entries {
				rc, sz, err := OpenZipEntry(zr, want.name, DefaultLimits())
				if err != nil {
					t.Fatalf("OpenZipEntry %q: %v", want.name, err)
				}
				if sz != int64(len(want.data)) {
					t.Fatalf("entry %q size = %d, want %d", want.name, sz, len(want.data))
				}
				got, err := io.ReadAll(rc)
				_ = rc.Close()
				if err != nil {
					t.Fatalf("ReadAll %q: %v", want.name, err)
				}
				if !bytes.Equal(got, want.data) {
					t.Fatalf("entry %q mismatch", want.name)
				}
			}

			// Not found.
			if _, _, err := OpenZipEntry(zr, "missing.bin", DefaultLimits()); !errors.Is(err, ErrNotFound) {
				t.Fatalf("missing entry err = %v, want ErrNotFound", err)
			}

			// Stored random-access view.
			pf, err := FindZipEntry(zr, "payload.bin")
			if err != nil {
				t.Fatalf("FindZipEntry payload.bin: %v", err)
			}
			sr, ssz, err := OpenZipStored(bytes.NewReader(raw), int64(len(raw)), pf)
			if err != nil {
				t.Fatalf("OpenZipStored: %v", err)
			}
			if ssz != int64(len(entries[1].data)) {
				t.Fatalf("stored size = %d, want %d", ssz, len(entries[1].data))
			}
			got := make([]byte, ssz)
			if _, err := sr.ReadAt(got, 0); err != nil {
				t.Fatalf("ReadAt stored: %v", err)
			}
			if !bytes.Equal(got, entries[1].data) {
				t.Fatal("stored payload mismatch")
			}

			// Compressed entry refused by OpenZipStored.
			mf, err := FindZipEntry(zr, "META-INF/com/android/metadata")
			if err != nil {
				t.Fatalf("FindZipEntry metadata: %v", err)
			}
			if _, _, err := OpenZipStored(bytes.NewReader(raw), int64(len(raw)), mf); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("OpenZipStored on deflated entry err = %v, want ErrUnsupported", err)
			}
		})
	}
}

func TestOpenZipLimits(t *testing.T) {
	// Entry count limit.
	var many []zipTestEntry
	for i := 0; i < 10; i++ {
		many = append(many, zipTestEntry{
			name:   fmt.Sprintf("f%02d.txt", i),
			method: zip.Store,
			data:   []byte("x"),
		})
	}
	rawMany := zipTestBuild(t, "", many)
	lim := DefaultLimits()
	lim.MaxDirEntries = 5
	if _, err := OpenZip(bytes.NewReader(rawMany), int64(len(rawMany)), lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("MaxDirEntries err = %v, want ErrLimit", err)
	}

	// Uncompressed entry size limit.
	big := zipTestBuild(t, "", []zipTestEntry{
		{name: "big.bin", method: zip.Deflate, data: bytes.Repeat([]byte("A"), 4096)},
	})
	lim = DefaultLimits()
	lim.MaxFileSize = 1024
	zrBig, err := OpenZip(bytes.NewReader(big), int64(len(big)), lim)
	if err != nil {
		t.Fatalf("OpenZip: %v", err)
	}
	if _, _, err := OpenZipEntry(zrBig, "big.bin", lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("MaxFileSize err = %v, want ErrLimit", err)
	}

	// Metadata limit on central directory.
	lim = DefaultLimits()
	lim.MaxMetadata = 32
	if _, err := OpenZip(bytes.NewReader(rawMany), int64(len(rawMany)), lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("MaxMetadata err = %v, want ErrLimit", err)
	}

	// MaxReadBytes limit.
	lim = DefaultLimits()
	lim.MaxReadBytes = 10
	if _, err := OpenZip(bytes.NewReader(rawMany), int64(len(rawMany)), lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("MaxReadBytes err = %v, want ErrLimit", err)
	}
}

func TestOpenZipDamaged(t *testing.T) {
	valid := zipTestBuild(t, "", []zipTestEntry{
		{name: "a.txt", method: zip.Deflate, data: []byte("hello world")},
	})

	// Truncated.
	for _, cut := range []int{0, 10, 21, len(valid) / 2, len(valid) - 1} {
		if _, err := OpenZip(bytes.NewReader(valid[:cut]), int64(cut), DefaultLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("cut=%d err = %v, want ErrFormat", cut, err)
		}
	}

	// Forged EOCD claiming 60000 entries in a tiny archive.
	forged := append([]byte(nil), valid...)
	eocdOff := len(forged) - zipEOCDMinLen
	binary.LittleEndian.PutUint16(forged[eocdOff+10:eocdOff+12], 60000)
	if _, err := OpenZip(bytes.NewReader(forged), int64(len(forged)), DefaultLimits()); !errors.Is(err, ErrLimit) {
		t.Fatalf("forged entry count err = %v, want ErrLimit", err)
	}

	// Forged EOCD claiming 100 entries with tiny CD size (under MaxDirEntries, fails consistency check).
	forged2 := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint16(forged2[eocdOff+10:eocdOff+12], 100)
	if _, err := OpenZip(bytes.NewReader(forged2), int64(len(forged2)), DefaultLimits()); !errors.Is(err, ErrFormat) {
		t.Fatalf("inconsistent entry count err = %v, want ErrFormat", err)
	}
}

func TestOpenZipEOCDMismatchAndForgedCD(t *testing.T) {
	t.Run("embedded-decoy-eocd-in-trailing-archive", func(t *testing.T) {
		marker := bytes.Repeat([]byte{'M'}, zipEOCDMinLen)
		raw := zipTestBuild(t, "", []zipTestEntry{
			{name: "f0.bin", method: zip.Store, data: marker},
			{name: "f1.txt", method: zip.Store, data: []byte("one")},
			{name: "f2.txt", method: zip.Store, data: []byte("two")},
			{name: "f3.txt", method: zip.Store, data: []byte("three")},
		})
		// Append 4 trailing bytes so the real EOCD (commentLen=0) does not reach EOF exactly,
		// while a decoy 0-entry EOCD inside f0.bin has commentLen reaching EOF exactly.
		crafted := append(append([]byte(nil), raw...), "JUNK"...)
		decoyPos := bytes.Index(crafted, marker)
		if decoyPos < 0 {
			t.Fatal("marker not found in zip")
		}
		var decoy [zipEOCDMinLen]byte
		binary.LittleEndian.PutUint32(decoy[0:4], zipEOCDSig)
		binary.LittleEndian.PutUint16(decoy[20:22], uint16(len(crafted)-(decoyPos+zipEOCDMinLen)))
		copy(crafted[decoyPos:decoyPos+zipEOCDMinLen], decoy[:])

		lim := DefaultLimits()
		lim.MaxDirEntries = 2
		if err := zipSrcCheckDirectory(bytes.NewReader(crafted), int64(len(crafted)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("zipSrcCheckDirectory err = %v, want ErrLimit", err)
		}
		if _, err := OpenZip(bytes.NewReader(crafted), int64(len(crafted)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenZip err = %v, want ErrLimit", err)
		}
	})

	t.Run("forged-zero-eocd-with-real-cd", func(t *testing.T) {
		raw := zipTestBuild(t, "", []zipTestEntry{
			{name: "a.txt", method: zip.Store, data: []byte("a")},
			{name: "b.txt", method: zip.Store, data: []byte("b")},
			{name: "c.txt", method: zip.Store, data: []byte("c")},
		})
		forged := append([]byte(nil), raw...)
		eocdOff := len(forged) - zipEOCDMinLen
		binary.LittleEndian.PutUint16(forged[eocdOff+8:eocdOff+10], 0)
		binary.LittleEndian.PutUint16(forged[eocdOff+10:eocdOff+12], 0)
		binary.LittleEndian.PutUint32(forged[eocdOff+12:eocdOff+16], 0)
		binary.LittleEndian.PutUint32(forged[eocdOff+16:eocdOff+20], 0)
		if err := zipSrcCheckDirectory(bytes.NewReader(forged), int64(len(forged)), DefaultLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("zipSrcCheckDirectory err = %v, want ErrFormat", err)
		}
		if _, err := OpenZip(bytes.NewReader(forged), int64(len(forged)), DefaultLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("OpenZip err = %v, want ErrFormat", err)
		}
	})

	t.Run("underreported-entry-count-in-eocd", func(t *testing.T) {
		raw := zipTestBuild(t, "", []zipTestEntry{
			{name: "f0.txt", method: zip.Store, data: []byte("0")},
			{name: "f1.txt", method: zip.Store, data: []byte("1")},
			{name: "f2.txt", method: zip.Store, data: []byte("2")},
			{name: "f3.txt", method: zip.Store, data: []byte("3")},
		})
		forged := append([]byte(nil), raw...)
		eocdOff := len(forged) - zipEOCDMinLen
		binary.LittleEndian.PutUint16(forged[eocdOff+8:eocdOff+10], 1)
		binary.LittleEndian.PutUint16(forged[eocdOff+10:eocdOff+12], 1)

		lim := DefaultLimits()
		lim.MaxDirEntries = 2
		if err := zipSrcCheckDirectory(bytes.NewReader(forged), int64(len(forged)), lim); !errors.Is(err, ErrLimit) {
			t.Fatalf("zipSrcCheckDirectory(max=2) err = %v, want ErrLimit", err)
		}
		if err := zipSrcCheckDirectory(bytes.NewReader(forged), int64(len(forged)), DefaultLimits()); !errors.Is(err, ErrFormat) {
			t.Fatalf("zipSrcCheckDirectory(default) err = %v, want ErrFormat", err)
		}
	})

	t.Run("zip64-without-32bit-sentinels", func(t *testing.T) {
		var buf bytes.Buffer
		var z64 [zip64EOCDMinLen]byte
		binary.LittleEndian.PutUint32(z64[0:4], zip64EOCDSig)
		binary.LittleEndian.PutUint64(z64[4:12], uint64(zip64EOCDMinLen-12))
		binary.LittleEndian.PutUint64(z64[24:32], 100000)
		binary.LittleEndian.PutUint64(z64[32:40], 100000)
		buf.Write(z64[:])

		var loc [zip64LocatorLen]byte
		binary.LittleEndian.PutUint32(loc[0:4], zip64LocatorSig)
		binary.LittleEndian.PutUint64(loc[8:16], 0)
		binary.LittleEndian.PutUint32(loc[16:20], 1)
		buf.Write(loc[:])

		var eocd [zipEOCDMinLen]byte
		binary.LittleEndian.PutUint32(eocd[0:4], zipEOCDSig)
		buf.Write(eocd[:])

		data := buf.Bytes()
		if err := zipSrcCheckDirectory(bytes.NewReader(data), int64(len(data)), DefaultLimits()); !errors.Is(err, ErrLimit) {
			t.Fatalf("zipSrcCheckDirectory err = %v, want ErrLimit", err)
		}
		if _, err := OpenZip(bytes.NewReader(data), int64(len(data)), DefaultLimits()); !errors.Is(err, ErrLimit) {
			t.Fatalf("OpenZip err = %v, want ErrLimit", err)
		}
	})
}

func TestOpenZipStoredExceedsMaxFileSize(t *testing.T) {
	payloadData := bytes.Repeat([]byte("CrAU"), 1024) // 4096 bytes
	metaData := []byte("pre-device=test\n")
	raw := zipTestBuild(t, "", []zipTestEntry{
		{name: "payload.bin", method: zip.Store, data: payloadData},
		{name: "META-INF/com/android/metadata", method: zip.Deflate, data: metaData},
	})

	lim := DefaultLimits()
	lim.MaxFileSize = 1024

	// Large stored entry must open in OpenZip and be range-readable via OpenZipStored.
	zr, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), lim)
	if err != nil {
		t.Fatalf("OpenZip with large stored entry: %v", err)
	}
	pf, err := FindZipEntry(zr, "payload.bin")
	if err != nil {
		t.Fatalf("FindZipEntry(payload.bin): %v", err)
	}
	sr, sz, err := OpenZipStored(bytes.NewReader(raw), int64(len(raw)), pf)
	if err != nil {
		t.Fatalf("OpenZipStored(payload.bin): %v", err)
	}
	if sz != int64(len(payloadData)) {
		t.Fatalf("stored size = %d, want %d", sz, len(payloadData))
	}
	got := make([]byte, sz)
	if n, err := sr.ReadAt(got, 0); err != nil || n != len(payloadData) {
		t.Fatalf("ReadAt stored: n=%d err=%v", n, err)
	}
	if !bytes.Equal(got, payloadData) {
		t.Fatal("stored payload data mismatch")
	}

	// Sequential OpenZipEntry must still enforce MaxFileSize on stored entries.
	if _, _, err := OpenZipEntry(zr, "payload.bin", lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("OpenZipEntry(payload.bin) err = %v, want ErrLimit", err)
	}

	// Small compressed entry remains readable via OpenZipEntry.
	rc, msz, err := OpenZipEntry(zr, "META-INF/com/android/metadata", lim)
	if err != nil {
		t.Fatalf("OpenZipEntry(metadata): %v", err)
	}
	mgot, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || msz != int64(len(metaData)) || !bytes.Equal(mgot, metaData) {
		t.Fatalf("metadata read = (%q, %d, %v), want (%q, %d, nil)", string(mgot), msz, err, string(metaData), len(metaData))
	}

	// A large compressed entry is still refused as a file to keep.
	rawDeflate := zipTestBuild(t, "", []zipTestEntry{
		{name: "big.bin", method: zip.Deflate, data: bytes.Repeat([]byte("Z"), 4096)},
	})
	zrDeflate, err := OpenZip(bytes.NewReader(rawDeflate), int64(len(rawDeflate)), lim)
	if err != nil {
		t.Fatalf("OpenZip: %v", err)
	}
	if _, _, err := OpenZipEntry(zrDeflate, "big.bin", lim); !errors.Is(err, ErrLimit) {
		t.Fatalf("OpenZipEntry with large deflated entry err = %v, want ErrLimit", err)
	}

	// Stored entry whose declared size exceeds archive size must fail with ErrFormat.
	forged := append([]byte(nil), raw...)
	eocdOff := len(forged) - zipEOCDMinLen
	cdOff := int(binary.LittleEndian.Uint32(forged[eocdOff+16 : eocdOff+20]))
	binary.LittleEndian.PutUint32(forged[cdOff+20:cdOff+24], uint32(len(forged)+4096))
	binary.LittleEndian.PutUint32(forged[cdOff+24:cdOff+28], uint32(len(forged)+4096))
	if _, err := OpenZip(bytes.NewReader(forged), int64(len(forged)), lim); !errors.Is(err, ErrFormat) {
		t.Fatalf("forged stored size err = %v, want ErrFormat", err)
	}
}

func TestOpenZipNegativeAndZeroLimits(t *testing.T) {
	raw := zipTestBuild(t, "", []zipTestEntry{
		{name: "a.txt", method: zip.Deflate, data: []byte("hello")},
	})

	negCases := []struct {
		name string
		mod  func(*Limits)
	}{
		{"MaxFileSize", func(l *Limits) { l.MaxFileSize = -1 }},
		{"MaxDirEntries", func(l *Limits) { l.MaxDirEntries = -1 }},
		{"MaxMetadata", func(l *Limits) { l.MaxMetadata = -1 }},
		{"MaxReadBytes", func(l *Limits) { l.MaxReadBytes = -1 }},
	}
	for _, tc := range negCases {
		t.Run("negative-"+tc.name, func(t *testing.T) {
			lim := DefaultLimits()
			tc.mod(&lim)
			if _, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), lim); !errors.Is(err, ErrLimit) {
				t.Fatalf("OpenZip(%s=-1) err = %v, want ErrLimit", tc.name, err)
			}
		})
	}

	zeroEntries := DefaultLimits()
	zeroEntries.MaxDirEntries = 0
	if _, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), zeroEntries); !errors.Is(err, ErrLimit) {
		t.Fatalf("OpenZip(MaxDirEntries=0) err = %v, want ErrLimit", err)
	}

	zeroFile := DefaultLimits()
	zeroFile.MaxFileSize = 0
	zrZero, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), zeroFile)
	if err != nil {
		t.Fatalf("OpenZip(MaxFileSize=0): %v", err)
	}
	if _, _, err := OpenZipEntry(zrZero, "a.txt", zeroFile); !errors.Is(err, ErrLimit) {
		t.Fatalf("OpenZipEntry(MaxFileSize=0 on deflate) err = %v, want ErrLimit", err)
	}

	zr, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), DefaultLimits())
	if err != nil {
		t.Fatalf("OpenZip: %v", err)
	}
	negFile := DefaultLimits()
	negFile.MaxFileSize = -1
	if _, _, err := OpenZipEntry(zr, "a.txt", negFile); !errors.Is(err, ErrLimit) {
		t.Fatalf("OpenZipEntry(MaxFileSize=-1) err = %v, want ErrLimit", err)
	}
	if _, _, err := OpenZipEntry(zr, "a.txt", zeroFile); !errors.Is(err, ErrLimit) {
		t.Fatalf("OpenZipEntry(MaxFileSize=0) err = %v, want ErrLimit", err)
	}
}

func FuzzZip(f *testing.F) {
	f.Add(zipTestBuild(f, "", []zipTestEntry{
		{name: "a.txt", method: zip.Store, data: []byte("hello")},
		{name: "b.txt", method: zip.Deflate, data: bytes.Repeat([]byte("abc"), 100)},
	}))
	f.Add(zipTestBuild(f, "zip comment", []zipTestEntry{
		{name: "system/build.prop", method: zip.Deflate, data: []byte("ro.product.device=cronos\n")},
	}))

	f.Fuzz(func(t *testing.T, data []byte) {
		lim := DefaultLimits()
		lim.MaxDirEntries = 64
		lim.MaxFileSize = 1 << 20
		lim.MaxMetadata = 256 << 10
		lim.MaxReadBytes = 2 << 20

		cr := &CountingReaderAt{R: bytes.NewReader(data), Max: lim.MaxReadBytes}
		zr, err := OpenZip(cr, int64(len(data)), lim)
		if err != nil {
			if cr.Read > lim.MaxReadBytes {
				t.Fatalf("read %d exceeds MaxReadBytes %d", cr.Read, lim.MaxReadBytes)
			}
			return
		}
		if len(zr.File) > lim.MaxDirEntries {
			t.Fatalf("entries %d exceeds MaxDirEntries %d", len(zr.File), lim.MaxDirEntries)
		}
		for i, entry := range zr.File {
			if i >= 4 {
				break
			}
			rc, _, err := OpenZipEntry(zr, entry.Name, lim)
			if err != nil {
				continue
			}
			_, _ = io.Copy(io.Discard, rc)
			_ = rc.Close()
		}
		if cr.Read > lim.MaxReadBytes {
			t.Fatalf("read %d exceeds MaxReadBytes %d", cr.Read, lim.MaxReadBytes)
		}
	})
}

// A compressed entry larger than MaxFileSize, an update's system.new.dat.br say, opens as a stream with
// OpenZipStream but not as a file to keep with OpenZipEntry.
func TestOpenZipStreamTakesAnEntryOverMaxFileSize(t *testing.T) {
	big := bytes.Repeat([]byte("block "), 4096)
	raw := zipTestBuild(t, "", []zipTestEntry{{name: "system.new.dat.br", method: zip.Deflate, data: big}})
	lim := DefaultLimits()
	lim.MaxFileSize = 1024
	zr, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), lim)
	if err != nil {
		t.Fatalf("OpenZip: %v", err)
	}
	if _, _, err := OpenZipEntry(zr, "system.new.dat.br", lim); !errors.Is(err, ErrLimit) {
		t.Errorf("OpenZipEntry err = %v, want ErrLimit", err)
	}
	rc, n, err := OpenZipStream(zr, "system.new.dat.br", lim)
	if err != nil {
		t.Fatalf("OpenZipStream: %v", err)
	}
	defer rc.Close()
	got, err := io.ReadAll(rc)
	if err != nil || n != int64(len(big)) || !bytes.Equal(got, big) {
		t.Fatalf("OpenZipStream read %d bytes (size %d), err %v", len(got), n, err)
	}
	lim.MaxReadBytes = 1024
	if _, err := OpenZip(bytes.NewReader(raw), int64(len(raw)), lim); !errors.Is(err, ErrLimit) {
		t.Errorf("an entry over MaxReadBytes: OpenZip err = %v, want ErrLimit", err)
	}
}
