package tflite

import "fmt"

// The Model table's metadata: a vector of (name, buffer index) entries, each naming a buffer of bytes.
// A tool can put what it likes there; TensorFlow Lite Micro ignores it.
const (
	modelMetadata  = 6
	metadataName   = 0
	metadataBuffer = 1
)

// Metadata is the bytes the model in raw keeps under name in its metadata, and whether it has that
// entry. A malformed file is an error, never a panic.
func Metadata(raw []byte, name string) (v []byte, ok bool, err error) {
	if len(raw) < 8 {
		return nil, false, errShort
	}
	defer func() {
		if r := recover(); r != nil {
			v, ok, err = nil, false, fmt.Errorf("tflite: malformed model: %v", r)
		}
	}()
	data := buf(raw)
	r := root(data)
	bufs := r.vec(modelBuffers, 4)
	for i, md := 0, r.vec(modelMetadata, 4); i < md.len(); i++ {
		t := md.table(i)
		if t.str(metadataName) != name {
			continue
		}
		b := int(t.u32f(metadataBuffer, 0))
		if b <= 0 || b >= bufs.len() {
			return nil, true, nil
		}
		bt := bufs.table(b)
		if bt.u64f(bufferOffset, 0) != 0 {
			return nil, false, fmt.Errorf("tflite: metadata %q is stored outside the file", name)
		}
		return append([]byte(nil), bt.vec(bufferData, 1).bytes()...), true, nil
	}
	return nil, false, nil
}
