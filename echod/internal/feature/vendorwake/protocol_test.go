package vendorwake

import (
	"bytes"
	"encoding/binary"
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
			wantErr: "expected 5 fields",
		},
		{
			name:    "too many fields",
			line:    "KW ALEXA 2 100 200 extra",
			wantErr: "expected 5 fields",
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
			name:    "end before begin",
			line:    "KW ALEXA 2 500 400",
			wantErr: "end 400 < begin 500",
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

func TestChildConfigEncodeDecode(t *testing.T) {
	cfg := Config{
		Store:      "/data/misc/techo5",
		HelperPath: "/usr/local/lib/techo5/pryon_stream",
		Properties: []string{"AudioPlayerState=1", "AlarmState=0"},
		Verbose:    true,
	}
	cc, err := cfg.toChildConfig()
	if err != nil {
		t.Fatalf("toChildConfig failed: %v", err)
	}
	if cc.UID != DefaultUID || cc.GID != DefaultGID {
		t.Errorf("defaults UID/GID = %d/%d, want %d/%d", cc.UID, cc.GID, DefaultUID, DefaultGID)
	}
	if cc.RootDir != DefaultRootDir {
		t.Errorf("default RootDir = %q, want %q", cc.RootDir, DefaultRootDir)
	}
	if cc.Manifest != "/system/local/models/keyword/en-US/ALEXA/pryon.manifest" {
		t.Errorf("default Manifest = %q", cc.Manifest)
	}
	if cc.MemoryLimitBytes != DefaultMemoryLimitBytes || cc.CPULimitSeconds != DefaultCPULimitSeconds {
		t.Errorf("default limits = (%d, %d), want (%d, %d)",
			cc.MemoryLimitBytes, cc.CPULimitSeconds, DefaultMemoryLimitBytes, DefaultCPULimitSeconds)
	}

	wire, err := encodeChildConfig(cc)
	if err != nil {
		t.Fatalf("encodeChildConfig failed: %v", err)
	}
	decoded, err := decodeChildConfig(bytes.NewReader(wire))
	if err != nil {
		t.Fatalf("decodeChildConfig failed: %v", err)
	}
	if decoded.StoreSystem != cc.StoreSystem ||
		decoded.HelperPath != cc.HelperPath ||
		decoded.Manifest != cc.Manifest ||
		decoded.RootDir != cc.RootDir ||
		decoded.UID != cc.UID ||
		decoded.GID != cc.GID ||
		decoded.MemoryLimitBytes != cc.MemoryLimitBytes ||
		decoded.CPULimitSeconds != cc.CPULimitSeconds ||
		decoded.Verbose != cc.Verbose ||
		!slices.Equal(decoded.Properties, cc.Properties) {
		t.Errorf("round-trip mismatch:\n got: %+v\nwant: %+v", decoded, cc)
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
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":0,"gid":1990,"memory_limit_bytes":1024,"cpu_limit_seconds":60}`,
			wantErr: "uid must be > 0",
		},
		{
			name:    "gid zero rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":0,"memory_limit_bytes":1024,"cpu_limit_seconds":60}`,
			wantErr: "gid must be > 0",
		},
		{
			name:    "manifest traversal rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/../etc/passwd","root_dir":"/run/vw","uid":1990,"gid":1990,"memory_limit_bytes":1024,"cpu_limit_seconds":60}`,
			wantErr: "must be a clean path under /system/",
		},
		{
			name:    "root dir slash rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/","uid":1990,"gid":1990,"memory_limit_bytes":1024,"cpu_limit_seconds":60}`,
			wantErr: "root_dir must not be /",
		},
		{
			name:    "relative helper path rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"rel/pryon_stream","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"memory_limit_bytes":1024,"cpu_limit_seconds":60}`,
			wantErr: "must be an absolute path",
		},
		{
			name:    "unknown json field rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"memory_limit_bytes":1024,"cpu_limit_seconds":60,"extra":true}`,
			wantErr: "decode child config",
		},
		{
			name:    "bad property value rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"memory_limit_bytes":1024,"cpu_limit_seconds":60,"properties":["foo=bar"]}`,
			wantErr: "value must be an integer",
		},
		{
			name:    "trailing json rejected",
			rawJSON: `{"store_system":"/s/vendor-wake/system","helper_path":"/h","manifest":"/system/m","root_dir":"/run/vw","uid":1990,"gid":1990,"memory_limit_bytes":1024,"cpu_limit_seconds":60}{}`,
			wantErr: "trailing data",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeChildConfig(strings.NewReader(tc.rawJSON))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("decodeChildConfig error = %v, want substring %q", err, tc.wantErr)
			}
		})
	}

	// Negative UID in Config must be rejected rather than defaulted.
	_, err := (Config{
		Store:      "/data/misc/techo5",
		HelperPath: "/usr/local/lib/techo5/pryon_stream",
		UID:        -1,
	}).toChildConfig()
	if err == nil || !strings.Contains(err.Error(), "uid must be > 0") {
		t.Fatalf("negative UID error = %v, want uid > 0 error", err)
	}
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
