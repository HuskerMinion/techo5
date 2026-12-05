package tflite

import "testing"

func TestV6Concatenation(t *testing.T) {
	a := tf([]int{1, 2, 2}, 1, 2, 3, 4)
	b := tf([]int{1, 1, 2}, 5, 6)
	y := out()
	if err := kernels[OpConcatenation](&OpDesc{axis: 1}, []*Tensor{a, b}, []*Tensor{y}); err != nil {
		t.Fatal(err)
	}
	shape(t, "concat", y.Shape, []int{1, 3, 2})
	f32(t, "concat", y.F32, []float32{1, 2, 3, 4, 5, 6})
}

func TestV6ScalarReshape(t *testing.T) {
	x := tf([]int{1, 1}, 2)
	target := &Tensor{Type: Int32, Shape: []int{0}, I32: []int32{}}
	y := out()
	if err := kernels[OpReshape](&OpDesc{}, []*Tensor{x, target}, []*Tensor{y}); err != nil {
		t.Fatal(err)
	}
	shape(t, "scalar reshape", y.Shape, []int{})
	f32(t, "scalar reshape", y.F32, []float32{2})
}

func TestV6Gather(t *testing.T) {
	x := tf([]int{1, 6, 2}, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12)
	indices := ti([]int{3}, 0, 2, 4)
	y := out()
	if err := kernels[OpGather](&OpDesc{axis: 1}, []*Tensor{x, indices}, []*Tensor{y}); err != nil {
		t.Fatal(err)
	}
	shape(t, "gather", y.Shape, []int{1, 3, 2})
	f32(t, "gather", y.F32, []float32{1, 2, 5, 6, 9, 10})
}

func TestV6TopK(t *testing.T) {
	x := tf([]int{1, 6}, 1, 9, 4, 7, 2, 8)
	k := ti([]int{1}, 3)
	values, indices := out(), &Tensor{Type: Int32}
	if err := kernels[OpTopK](&OpDesc{}, []*Tensor{x, k}, []*Tensor{values, indices}); err != nil {
		t.Fatal(err)
	}
	f32(t, "top-k values", values.F32, []float32{9, 8, 7})
	if got := indices.I32; len(got) != 3 || got[0] != 1 || got[1] != 5 || got[2] != 3 {
		t.Fatalf("indices %v", got)
	}
}

func TestV6Abs(t *testing.T) {
	x := tf([]int{4}, -2.5, 0, 1.5, -3)
	y := out()
	if err := kernels[OpAbs](&OpDesc{}, []*Tensor{x}, []*Tensor{y}); err != nil {
		t.Fatal(err)
	}
	f32(t, "abs", y.F32, []float32{2.5, 0, 1.5, 3})
}
