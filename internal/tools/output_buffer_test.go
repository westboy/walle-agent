package tools

import (
	"bytes"
	"testing"
)

func TestBoundedBufferNeverExceedsLimit(t *testing.T) {
	buffer := NewBoundedBuffer(8)
	input := bytes.Repeat([]byte("abcdefghij"), 4)
	n, err := buffer.Write(input)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if n != len(input) {
		t.Fatalf("write returned %d, want %d to drain the producer", n, len(input))
	}
	if buffer.Len() != 8 || buffer.String() != "abcdefgh" {
		t.Fatalf("bounded content = %q len=%d", buffer.String(), buffer.Len())
	}
	if !buffer.Truncated() {
		t.Fatal("excess input must set the truncation marker")
	}
}

func TestBoundedBufferTracksOverflowAcrossWrites(t *testing.T) {
	buffer := NewBoundedBuffer(4)
	if _, err := buffer.Write([]byte("ab")); err != nil {
		t.Fatal(err)
	}
	if buffer.Truncated() {
		t.Fatal("under-limit write must not truncate")
	}
	if _, err := buffer.Write([]byte("cd")); err != nil {
		t.Fatal(err)
	}
	if buffer.Truncated() {
		t.Fatal("exact-limit write must not truncate")
	}
	if _, err := buffer.Write([]byte("ef")); err != nil {
		t.Fatal(err)
	}
	if buffer.String() != "abcd" || !buffer.Truncated() {
		t.Fatalf("unexpected bounded buffer %q truncated=%v", buffer.String(), buffer.Truncated())
	}
}
