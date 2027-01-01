package sandbox

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestParseKWLine(t *testing.T) {
	tests := []struct {
		name    string
		line    string
		want    Detection
		wantKW  bool
		wantErr string
	}{
		{
			name:   "valid accept",
			line:   "KW ALEXA 2 16000 32000",
			want:   Detection{Keyword: "ALEXA", Type: 2, Begin: 16000, End: 32000},
			wantKW: true,
		},
		{
			name:   "valid near miss with trailing CRLF",
			line:   "KW ALEXA 0 4000 12000\r\n",
			want:   Detection{Keyword: "ALEXA", Type: 0, Begin: 4000, End: 12000},
			wantKW: true,
		},
		{
			name:   "non-KW READY",
			line:   "READY",
			wantKW: false,
		},
		{
			name:   "non-KW RESTART",
			line:   "RESTART 1 ok",
			wantKW: false,
		},
		{
			name:   "non-KW END",
			line:   "END 48000",
			wantKW: false,
		},
		{
			name:   "empty line",
			line:   "   ",
			wantKW: false,
		},
		{
			name:    "too few fields",
			line:    "KW ALEXA 2 100",
			wantErr: "expected 5 or 6 fields",
		},
		{
			name:    "too many fields",
			line:    "KW ALEXA 2 100 200 1 extra",
			wantErr: "expected 5 or 6 fields",
		},
		{
			name:   "model set given (helper running several)",
			line:   "KW COMPUTER 2 100 200 1",
			want:   Detection{Keyword: "COMPUTER", Type: 2, Begin: 100, End: 200, Set: 1},
			wantKW: true,
		},
		{
			name:    "model set not a number",
			line:    "KW ALEXA 2 100 200 extra",
			wantErr: "malformed KW model set",
		},
		{
			name:    "model set out of range",
			line:    "KW ALEXA 2 100 200 4",
			wantErr: "malformed KW model set",
		},
		{
			name:    "negative model set",
			line:    "KW ALEXA 2 100 200 -1",
			wantErr: "malformed KW model set",
		},
		{
			name:    "bad type",
			line:    "KW ALEXA accept 100 200",
			wantErr: "malformed KW type",
		},
		{
			name:    "bad begin",
			line:    "KW ALEXA 2 -5 200",
			wantErr: "malformed KW begin",
		},
		{
			name:    "bad end",
			line:    "KW ALEXA 2 100 nope",
			wantErr: "malformed KW end",
		},
		{
			name:   "valid underscore and digits",
			line:   "KW WAKE_WORD_1 2 0 16000",
			want:   Detection{Keyword: "WAKE_WORD_1", Type: 2, Begin: 0, End: 16000},
			wantKW: true,
		},
		{
			name:   "valid max 32-char keyword",
			line:   "KW " + strings.Repeat("A", 32) + " 2 0 100",
			want:   Detection{Keyword: strings.Repeat("A", 32), Type: 2, Begin: 0, End: 100},
			wantKW: true,
		},
		{
			name:    "invalid lowercase keyword",
			line:    "KW alexa 2 100 200",
			wantErr: "invalid KW keyword",
		},
		{
			name:    "invalid punctuation in keyword",
			line:    "KW ALEXA! 2 100 200",
			wantErr: "invalid KW keyword",
		},
		{
			name:    "invalid escape sequence in keyword",
			line:    "KW ALEXA\x1b[31m 2 100 200",
			wantErr: "invalid KW keyword",
		},
		{
			name:    "invalid 33-char keyword",
			line:    "KW " + strings.Repeat("A", 33) + " 2 100 200",
			wantErr: "invalid KW keyword",
		},
		{
			// Passed through for the Runner to judge (#866): the accept still happened.
			name:   "end before begin",
			line:   "KW ALEXA 2 500 400",
			wantKW: true,
			want:   Detection{Keyword: "ALEXA", Type: 2, Begin: 500, End: 400},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, isKW, err := ParseKWLine(tc.line)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseKWLine(%q) err = %v, want substring %q", tc.line, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseKWLine(%q) unexpected error: %v", tc.line, err)
			}
			if isKW != tc.wantKW {
				t.Fatalf("ParseKWLine(%q) isKW = %v, want %v", tc.line, isKW, tc.wantKW)
			}
			if got != tc.want {
				t.Errorf("ParseKWLine(%q) = %+v, want %+v", tc.line, got, tc.want)
			}
		})
	}
	if _, _, err := ParseKWLine("KW bad!kw 2 10 20"); !errors.Is(err, ErrInvalidKeyword) {
		t.Fatalf("ParseKWLine invalid keyword err = %v, want ErrInvalidKeyword", err)
	}
}

func TestDefaultManifest(t *testing.T) {
	got, err := DefaultManifest("en-US")
	if err != nil {
		t.Fatalf("DefaultManifest(en-US) failed: %v", err)
	}
	want := "/system/local/models/keyword/en-US/ALEXA/pryon.manifest"
	if got != want {
		t.Errorf("DefaultManifest(en-US) = %q, want %q", got, want)
	}

	for _, bad := range []string{"", ".", "..", "../en-US", "en-US/ALEXA", `en-US\ALEXA`} {
		if _, err := DefaultManifest(bad); err == nil {
			t.Errorf("DefaultManifest(%q) succeeded, want error", bad)
		}
	}
}

func TestWordManifest(t *testing.T) {
	got, err := WordManifest("de-DE", "COMPUTER")
	if err != nil {
		t.Fatalf("WordManifest(de-DE, COMPUTER) failed: %v", err)
	}
	if want := "/system/local/models/keyword/de-DE/COMPUTER/pryon.manifest"; got != want {
		t.Errorf("WordManifest(de-DE, COMPUTER) = %q, want %q", got, want)
	}
	for _, bad := range []string{"", "computer", "../ALEXA", "ALEXA/STOP", ".."} {
		if _, err := WordManifest("en-US", bad); err == nil {
			t.Errorf("WordManifest(en-US, %q) succeeded, want error", bad)
		}
	}
}

func TestChildConfigExtraManifests(t *testing.T) {
	alexa, _ := DefaultManifest("en-US")
	computer, _ := WordManifest("en-US", "COMPUTER")
	cfg := Config{
		Store:          "/data/misc/techo5",
		HelperPath:     "/usr/local/lib/techo5/pryon_stream",
		Manifest:       alexa,
		ExtraManifests: []string{computer},
		UID:            DefaultUID,
		GID:            DefaultGID,
	}
	cc, err := cfg.ToChildConfig()
	if err != nil {
		t.Fatalf("ToChildConfig failed: %v", err)
	}
	wire, err := EncodeChildConfig(cc)
	if err != nil {
		t.Fatalf("EncodeChildConfig failed: %v", err)
	}
	decoded, err := DecodeChildConfig(bytes.NewReader(wire))
	if err != nil {
		t.Fatalf("DecodeChildConfig failed: %v", err)
	}
	if !slices.Equal(decoded.ExtraManifests, []string{computer}) {
		t.Errorf("ExtraManifests = %v, want [%s]", decoded.ExtraManifests, computer)
	}

	for name, extra := range map[string][]string{
		"duplicate": {alexa},
		"traversal": {"/system/../etc/passwd"},
		"outside":   {"/data/m"},
		"too many":  {computer, computer + "2", computer + "3", computer + "4"},
		"nul byte":  {"/system/m\x00"},
		"relative":  {"system/m"},
	} {
		c := cc
		c.ExtraManifests = extra
		if err := c.Validate(); err == nil {
			t.Errorf("%s: Validate accepted extra manifests %q", name, extra)
		}
	}
}

func TestChildConfigEncodeDecode(t *testing.T) {
	cfg := Config{
		Store:      "/data/misc/techo5",
		HelperPath: "/usr/local/lib/techo5/pryon_stream",
		UID:        DefaultUID,
		GID:        DefaultGID,
		Properties: []string{"AudioPlayerState=1", "AlarmState=0"},
		Verbose:    true,
	}
	cc, err := cfg.ToChildConfig()
	if err != nil {
		t.Fatalf("ToChildConfig failed: %v", err)
	}
	if cc.UID != DefaultUID || cc.GID != DefaultGID {
		t.Errorf("UID/GID = %d/%d, want %d/%d", cc.UID, cc.GID, DefaultUID, DefaultGID)
	}
	if cc.ParentPID <= 0 {
		t.Errorf("ParentPID = %d, want > 0", cc.ParentPID)
	}
	if cc.RootDir != DefaultRootDir {
		t.Errorf("default RootDir = %q, want %q", cc.RootDir, DefaultRootDir)
	}
	if cc.Manifest != "/system/local/models/keyword/en-US/ALEXA/pryon.manifest" {
		t.Errorf("default Manifest = %q", cc.Manifest)
	}
	if DefaultMemoryLimitBytes != 512*1024*1024 {
		t.Errorf("DefaultMemoryLimitBytes = %d, want 512 MiB", DefaultMemoryLimitBytes)
	}
	if cc.MemoryLimitBytes != DefaultMemoryLimitBytes || cc.CPULimitSeconds != 0 || cc.NoMemoryLimit {
		t.Errorf("default limits = (%d, %d, noMem=%v), want (%d, 0, false)",
			cc.MemoryLimitBytes, cc.CPULimitSeconds, cc.NoMemoryLimit, DefaultMemoryLimitBytes)
	}

	wire, err := EncodeChildConfig(cc)
	if err != nil {
		t.Fatalf("EncodeChildConfig failed: %v", err)
	}
	decoded, err := DecodeChildConfig(bytes.NewReader(wire))
	if err != nil {
		t.Fatalf("DecodeChildConfig failed: %v", err)
	}
	if decoded.StoreSystem != cc.StoreSystem ||
		decoded.HelperPath != cc.HelperPath ||
		decoded.Manifest != cc.Manifest ||
		decoded.RootDir != cc.RootDir ||
		decoded.UID != cc.UID ||
		decoded.GID != cc.GID ||
		decoded.ParentPID != cc.ParentPID ||
		decoded.MemoryLimitBytes != cc.MemoryLimitBytes ||
		decoded.CPULimitSeconds != cc.CPULimitSeconds ||
		decoded.Verbose != cc.Verbose ||
		!slices.Equal(decoded.Properties, cc.Properties) {
		t.Errorf("round-trip mismatch:\n got: %+v\nwant: %+v", decoded, cc)
	}
}

func TestChildConfigPipeRoundTrip(t *testing.T) {
	cfg := Config{
		Store:            "/data/misc/techo5",
		HelperPath:       DefaultHelperPath,
		ExecPath:         DefaultExecPath,
		RootDir:          DefaultRootDir,
		UID:              DefaultUID + 1,
		GID:              DefaultGID + 1,
		MemoryLimitBytes: 128 * 1024 * 1024,
		CPULimitSeconds:  30,
		Properties:       []string{"AudioPlayerState=1"},
		Verbose:          true,
		Trace:            true,
		SeccompLog:       true,
	}
	cc, err := cfg.ToChildConfig()
	if err != nil {
		t.Fatalf("ToChildConfig failed: %v", err)
	}
	payload, err := EncodeChildConfig(cc)
	if err != nil {
		t.Fatalf("EncodeChildConfig failed: %v", err)
	}

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe failed: %v", err)
	}
	defer r.Close()

	writeErrCh := make(chan error, 1)
	go func() {
		_, werr := w.Write(payload)
		cerr := w.Close()
		if werr != nil {
			writeErrCh <- werr
			return
		}
		writeErrCh <- cerr
	}()

	decoded, err := DecodeChildConfig(r)
	if err != nil {
		t.Fatalf("DecodeChildConfig from pipe failed: %v", err)
	}
	if err := <-writeErrCh; err != nil {
		t.Fatalf("pipe writer failed: %v", err)
	}

	if decoded.StoreSystem != cc.StoreSystem ||
		decoded.HelperPath != cc.HelperPath ||
		decoded.Manifest != cc.Manifest ||
		decoded.RootDir != cc.RootDir ||
		decoded.UID != cc.UID ||
		decoded.GID != cc.GID ||
		decoded.ParentPID != cc.ParentPID ||
		decoded.MemoryLimitBytes != cc.MemoryLimitBytes ||
		decoded.NoMemoryLimit != cc.NoMemoryLimit ||
		decoded.CPULimitSeconds != cc.CPULimitSeconds ||
		decoded.Verbose != cc.Verbose ||
		decoded.Trace != cc.Trace ||
		decoded.SeccompLog != cc.SeccompLog ||
		!slices.Equal(decoded.Properties, cc.Properties) {
		t.Errorf("pipe round-trip mismatch:\n got: %+v\nwant: %+v", decoded, cc)
	}
}

func TestChildConfigValidationRejectsUnsafe(t *testing.T) {
	tests := []struct {
		name    string
		rawJSON string
		wantErr string
	}{
		{
			name:    "empty input",
			rawJSON: "",
			wantErr: "empty child config",
		},
		{
			name:    "uid zero rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":0,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024}`,
			wantErr: "outside reserved range 1990-1999",
		},
		{
			name:    "uid below reserved range rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1989,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024}`,
			wantErr: "outside reserved range 1990-1999",
		},
		{
			name:    "uid above reserved range rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":2000,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024}`,
			wantErr: "outside reserved range 1990-1999",
		},
		{
			name:    "gid zero rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":0,"parent_pid":100,"memory_limit_bytes":1024}`,
			wantErr: "outside reserved range 1990-1999",
		},
		{
			name:    "parent_pid zero rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":0,"memory_limit_bytes":1024}`,
			wantErr: "parent_pid must be > 0",
		},
		{
			name:    "manifest traversal rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/../etc/passwd","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024}`,
			wantErr: "must be a clean path under /system/",
		},
		{
			name:    "root dir slash rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024}`,
			wantErr: "root_dir must not be /",
		},
		{
			name:    "relative helper path rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"rel/pryon_stream","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024}`,
			wantErr: "must be an absolute path",
		},
		{
			name:    "unknown json field rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024,"extra":true}`,
			wantErr: "decode child config",
		},
		{
			name:    "bad property value rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024,"properties":["foo=bar"]}`,
			wantErr: "value must be an integer",
		},
		{
			name:    "trailing json rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024}{}`,
			wantErr: "trailing data",
		},
		{
			name:    "memory_limit_bytes zero without no_memory_limit rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":0}`,
			wantErr: "memory_limit_bytes must be > 0",
		},
		{
			name:    "memory_limit_bytes nonzero with no_memory_limit rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":1024,"no_memory_limit":true}`,
			wantErr: "memory_limit_bytes must be 0 when no_memory_limit is set",
		},
		{
			name:    "memory_limit_bytes above 32-bit rlim_t max rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"parent_pid":100,"memory_limit_bytes":4294967296}`,
			wantErr: "exceeds maximum",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeChildConfig(strings.NewReader(tc.rawJSON))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("DecodeChildConfig error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}

	// Config.UID outside the reserved 1990-1999 range (including 0) must be rejected.
	for _, badUID := range []int{-1, 0, 1, 1000, 1989, 2000, 65534} {
		_, err := (Config{
			Store:      "/data/misc/techo5",
			HelperPath: "/usr/local/lib/techo5/pryon_stream",
			UID:        badUID,
			GID:        DefaultGID,
		}).ToChildConfig()
		if err == nil || !strings.Contains(err.Error(), "outside reserved range 1990-1999") {
			t.Fatalf("UID=%d error = %v, want reserved range error", badUID, err)
		}
	}
	for id := ReservedUIDMin; id <= ReservedUIDMax; id++ {
		if _, err := (Config{
			Store:      "/data/misc/techo5",
			HelperPath: "/usr/local/lib/techo5/pryon_stream",
			UID:        id,
			GID:        id,
		}).ToChildConfig(); err != nil {
			t.Fatalf("UID/GID=%d unexpectedly rejected: %v", id, err)
		}
	}
}

func TestChildConfigTraceAndNoMemoryLimit(t *testing.T) {
	t.Run("VENDORWAKE_TRACE env enables trace", func(t *testing.T) {
		t.Setenv("VENDORWAKE_TRACE", "1")
		cc, err := (Config{
			Store:      "/data/misc/techo5",
			HelperPath: DefaultHelperPath,
			UID:        DefaultUID,
			GID:        DefaultGID,
		}).ToChildConfig()
		if err != nil {
			t.Fatalf("ToChildConfig failed: %v", err)
		}
		if !cc.Trace {
			t.Fatal("cc.Trace = false when VENDORWAKE_TRACE=1, want true")
		}
	})

	t.Run("NoMemoryLimit round-trip", func(t *testing.T) {
		t.Setenv("VENDORWAKE_TRACE", "")
		cc, err := (Config{
			Store:         "/data/misc/techo5",
			HelperPath:    DefaultHelperPath,
			UID:           DefaultUID,
			GID:           DefaultGID,
			NoMemoryLimit: true,
		}).ToChildConfig()
		if err != nil {
			t.Fatalf("ToChildConfig(NoMemoryLimit) failed: %v", err)
		}
		if !cc.NoMemoryLimit || cc.MemoryLimitBytes != 0 {
			t.Fatalf("got NoMemoryLimit=%v MemoryLimitBytes=%d, want true and 0", cc.NoMemoryLimit, cc.MemoryLimitBytes)
		}
		wire, err := EncodeChildConfig(cc)
		if err != nil {
			t.Fatalf("EncodeChildConfig failed: %v", err)
		}
		decoded, err := DecodeChildConfig(bytes.NewReader(wire))
		if err != nil {
			t.Fatalf("DecodeChildConfig failed: %v", err)
		}
		if !decoded.NoMemoryLimit || decoded.MemoryLimitBytes != 0 {
			t.Fatalf("decoded NoMemoryLimit=%v MemoryLimitBytes=%d, want true and 0", decoded.NoMemoryLimit, decoded.MemoryLimitBytes)
		}
	})

	t.Run("NoMemoryLimit with nonzero MemoryLimitBytes rejected", func(t *testing.T) {
		_, err := (Config{
			Store:            "/data/misc/techo5",
			HelperPath:       DefaultHelperPath,
			UID:              DefaultUID,
			GID:              DefaultGID,
			NoMemoryLimit:    true,
			MemoryLimitBytes: 128 * 1024 * 1024,
		}).ToChildConfig()
		if err == nil || !strings.Contains(err.Error(), "memory_limit_bytes must be 0") {
			t.Fatalf("expected conflict error, got %v", err)
		}
	})
}

// buildTestWAV assembles a minimal RIFF/WAVE byte slice for WAV parser tests.
func buildTestWAV(format uint16, channels uint16, rate uint32, bits uint16, extraChunk bool, pcm []byte) []byte {
	var body bytes.Buffer

	var fmtBuf [16]byte
	binary.LittleEndian.PutUint16(fmtBuf[0:2], format)
	binary.LittleEndian.PutUint16(fmtBuf[2:4], channels)
	binary.LittleEndian.PutUint32(fmtBuf[4:8], rate)
	binary.LittleEndian.PutUint32(fmtBuf[8:12], rate*uint32(channels)*uint32(bits)/8)
	binary.LittleEndian.PutUint16(fmtBuf[12:14], channels*bits/8)
	binary.LittleEndian.PutUint16(fmtBuf[14:16], bits)

	writeChunk := func(id string, payload []byte) {
		body.WriteString(id)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(payload)))
		body.Write(sz[:])
		body.Write(payload)
		if len(payload)%2 == 1 {
			body.WriteByte(0)
		}
	}

	writeChunk("fmt ", fmtBuf[:])
	if extraChunk {
		// Odd-length LIST chunk verifies padding handling between fmt and data.
		writeChunk("LIST", []byte("abc"))
	}
	if pcm != nil {
		writeChunk("data", pcm)
	}

	var out bytes.Buffer
	out.WriteString("RIFF")
	var riffSize [4]byte
	binary.LittleEndian.PutUint32(riffSize[:], uint32(4+body.Len()))
	out.Write(riffSize[:])
	out.WriteString("WAVE")
	out.Write(body.Bytes())
	return out.Bytes()
}

func TestParseWAVPCM16(t *testing.T) {
	var pcm [6]byte
	binary.LittleEndian.PutUint16(pcm[0:2], uint16(100))
	s2 := int16(-200)
	binary.LittleEndian.PutUint16(pcm[2:4], uint16(s2))
	binary.LittleEndian.PutUint16(pcm[4:6], uint16(32767))

	valid := buildTestWAV(wavFormatPCM, 1, SampleRate, 16, true, pcm[:])
	got, err := ParseWAVPCM16(valid)
	if err != nil {
		t.Fatalf("ParseWAVPCM16(valid) failed: %v", err)
	}
	want := []int16{100, -200, 32767}
	if !slices.Equal(got, want) {
		t.Errorf("samples = %v, want %v", got, want)
	}

	tests := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{
			name:    "not a wav",
			data:    []byte("not-a-riff-file"),
			wantErr: "missing RIFF/WAVE header",
		},
		{
			name:    "wrong sample rate",
			data:    buildTestWAV(wavFormatPCM, 1, 44100, 16, false, pcm[:]),
			wantErr: "44100 Hz",
		},
		{
			name:    "stereo rejected",
			data:    buildTestWAV(wavFormatPCM, 2, SampleRate, 16, false, pcm[:]),
			wantErr: "2 ch",
		},
		{
			name:    "8-bit rejected",
			data:    buildTestWAV(wavFormatPCM, 1, SampleRate, 8, false, pcm[:]),
			wantErr: "8-bit",
		},
		{
			name:    "IEEE float rejected",
			data:    buildTestWAV(wavFormatFloat, 1, SampleRate, 32, false, pcm[:]),
			wantErr: "IEEE float",
		},
		{
			name:    "missing data chunk",
			data:    buildTestWAV(wavFormatPCM, 1, SampleRate, 16, false, nil),
			wantErr: "no data chunk",
		},
		{
			name:    "empty data chunk",
			data:    buildTestWAV(wavFormatPCM, 1, SampleRate, 16, false, []byte{}),
			wantErr: "data chunk is empty",
		},
		{
			name:    "odd length data chunk",
			data:    buildTestWAV(wavFormatPCM, 1, SampleRate, 16, false, []byte{1, 2, 3}),
			wantErr: "odd length",
		},
		{
			name:    "truncated data chunk",
			data:    valid[:len(valid)-2],
			wantErr: "truncated WAV file",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseWAVPCM16(tc.data)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("ParseWAVPCM16(%s) err = %v, want substring %q", tc.name, err, tc.wantErr)
			}
		})
	}
}
