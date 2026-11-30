package rag

import (
	"errors"
	"math"
	"testing"
)

func TestCosineSimilarity(t *testing.T) {
	cases := []struct {
		name string
		a, b []float64
		want float64
	}{
		{"同向得 1", []float64{1, 2, 3}, []float64{2, 4, 6}, 1},
		{"正交得 0", []float64{1, 0}, []float64{0, 1}, 0},
		{"零向量不 panic 得 0", []float64{0, 0}, []float64{1, 1}, 0},
		{"两侧零向量得 0", []float64{0}, []float64{0}, 0},
		{"维度不一致得 0", []float64{1, 2}, []float64{1, 2, 3}, 0},
		{"空向量得 0", nil, nil, 0},
		{"已知夹角 45 度", []float64{1, 0}, []float64{1, 1}, 1 / math.Sqrt2},
	}
	for _, tc := range cases {
		got := Cosine(tc.a, tc.b)
		if math.Abs(got-tc.want) > 1e-9 {
			t.Errorf("%s: Cosine(%v, %v) = %v, want %v", tc.name, tc.a, tc.b, got, tc.want)
		}
	}
}

func TestFloat32BlobRoundtrip(t *testing.T) {
	v := []float64{0.5, -1.25, 3, 0}
	blob := EncodeFloat32(v)
	if len(blob) != len(v)*4 {
		t.Fatalf("expected %d bytes, got %d", len(v)*4, len(blob))
	}
	got, err := DecodeFloat32(blob)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != len(v) {
		t.Fatalf("expected %d values, got %d", len(v), len(got))
	}
	for i := range v {
		if got[i] != v[i] {
			t.Fatalf("value %d: got %v want %v", i, got[i], v[i])
		}
	}
}

func TestDecodeFloat32RejectsCorruptBlob(t *testing.T) {
	if _, err := DecodeFloat32([]byte{1, 2, 3}); !errors.Is(err, ErrCorruptEmbedding) {
		t.Fatalf("expected ErrCorruptEmbedding, got %v", err)
	}
}
