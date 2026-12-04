package tflite

import (
	"encoding/binary"
	"testing"
)

// fb builds a minimal flatbuffer: tables with only uoffset and u32 fields, every reference forward.
type fb struct{ b []byte }

func (f *fb) align() {
	for len(f.b)%4 != 0 {
		f.b = append(f.b, 0)
	}
}
func (f *fb) u32(v uint32) int {
	f.align()
	p := len(f.b)
	f.b = binary.LittleEndian.AppendUint32(f.b, v)
	return p
}
func (f *fb) patch(at, target int) { binary.LittleEndian.PutUint32(f.b[at:], uint32(target-at)) }

// table writes a vtable and a table of n 4-byte fields (all present) and returns the table's position
// and each field's position, for patching.
func (f *fb) table(n int) (int, []int) {
	f.align()
	vt := len(f.b)
	f.b = binary.LittleEndian.AppendUint16(f.b, uint16(4+2*n))
	f.b = binary.LittleEndian.AppendUint16(f.b, uint16(4+4*n))
	for i := range n {
		f.b = binary.LittleEndian.AppendUint16(f.b, uint16(4+4*i))
	}
	f.align()
	t := len(f.b)
	f.b = binary.LittleEndian.AppendUint32(f.b, uint32(int32(t-vt)))
	fields := make([]int, n)
	for i := range n {
		fields[i] = f.u32(0)
	}
	return t, fields
}

// model is a file whose metadata maps name to value (stored in buffer 1).
func model(name, value string) []byte {
	f := &fb{}
	rootAt := f.u32(0)
	// The Model table needs slots up to 6: 0..6, of which buffers (4) and metadata (6) are used.
	mt, mf := f.table(7)
	f.patch(rootAt, mt)
	// buffers: [empty buffer 0, buffer 1 holding value]
	vecAt := f.u32(2)
	e0, e1 := f.u32(0), f.u32(0)
	f.patch(mf[modelBuffers], vecAt)
	b0, _ := f.table(1)
	f.patch(e0, b0)
	b1, b1f := f.table(1)
	f.patch(e1, b1)
	data := f.u32(uint32(len(value)))
	f.b = append(f.b, value...)
	f.patch(b1f[bufferData], data)
	// metadata: [{name, buffer 1}]
	mdv := f.u32(1)
	me := f.u32(0)
	f.patch(mf[modelMetadata], mdv)
	m, mfld := f.table(2)
	f.patch(me, m)
	binary.LittleEndian.PutUint32(f.b[mfld[metadataBuffer]:], 1)
	s := f.u32(uint32(len(name)))
	f.b = append(f.b, name...)
	f.b = append(f.b, 0)
	f.patch(mfld[metadataName], s)
	f.align()
	return f.b
}

func TestMetadata(t *testing.T) {
	raw := model("mww_feature_frontend", "zserge")
	v, ok, err := Metadata(raw, "mww_feature_frontend")
	if err != nil || !ok || string(v) != "zserge" {
		t.Fatalf("Metadata = %q, %v, %v", v, ok, err)
	}
	if _, ok, err := Metadata(raw, "something_else"); ok || err != nil {
		t.Fatalf("an entry that is not there: ok=%v err=%v", ok, err)
	}
	if _, _, err := Metadata(raw[:len(raw)/2], "mww_feature_frontend"); err == nil {
		t.Log("a cut file read without error (its entry may lie in the first half)")
	}
	if _, _, err := Metadata([]byte{1, 2}, "x"); err == nil {
		t.Fatal("a file too short to be a model gave no error")
	}
}

func FuzzMetadata(f *testing.F) {
	f.Add(model("mww_feature_frontend", "tflm"))
	f.Fuzz(func(t *testing.T, b []byte) { _, _, _ = Metadata(b, "mww_feature_frontend") })
}
