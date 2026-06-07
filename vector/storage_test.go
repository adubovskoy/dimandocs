package vector

import (
	"math"
	"testing"
)

func TestBlobFloat32RoundTrip(t *testing.T) {
	in := []float32{0, 1, -1, 3.14159, 2.71828, 1e-3}
	blob := float32SliceToBlob(in)
	out := blobToFloat32Slice(blob)
	if len(out) != len(in) {
		t.Fatalf("len = %d, want %d", len(out), len(in))
	}
	for i := range in {
		if math.Abs(float64(out[i]-in[i])) > 1e-9 {
			t.Errorf("index %d: got %v want %v", i, out[i], in[i])
		}
	}
}
