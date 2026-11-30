package rag

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSplitChunksEmptyAndWhitespace(t *testing.T) {
	if got := SplitChunks(""); got != nil {
		t.Fatalf("empty text should yield no chunks, got %v", got)
	}
	if got := SplitChunks("  \n\n\t\n  "); got != nil {
		t.Fatalf("whitespace-only text should yield no chunks, got %v", got)
	}
}

func TestSplitChunksShortTextSingleChunk(t *testing.T) {
	text := "第一段内容。\n第二行。"
	got := SplitChunks(text)
	if len(got) != 1 || got[0] != text {
		t.Fatalf("expected single chunk %q, got %v", text, got)
	}
}

func TestSplitChunksMergesParagraphsUpToTarget(t *testing.T) {
	// 两段各 300 字：合计含连接符 601 ≤ 目标 800，应聚合为一块
	text := strings.Repeat("甲", 300) + "\n\n" + strings.Repeat("乙", 300)
	got := SplitChunks(text)
	if len(got) != 1 {
		t.Fatalf("expected 1 merged chunk, got %d: %q", len(got), got)
	}
	if !strings.Contains(got[0], "甲") || !strings.Contains(got[0], "乙") {
		t.Fatalf("merged chunk missing content: %q", got[0])
	}
}

func TestSplitChunksOverlapBetweenChunks(t *testing.T) {
	// 三段各 400 字：两两聚合均超目标 800，切成三块；后块应带前块 120 字尾部重叠
	text := strings.Repeat("甲", 400) + "\n\n" + strings.Repeat("乙", 400) + "\n\n" + strings.Repeat("丙", 400)
	got := SplitChunks(text)
	if len(got) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(got))
	}
	if !strings.HasPrefix(got[1], strings.Repeat("甲", ChunkOverlap)) {
		t.Fatalf("chunk 2 should start with chunk 1 tail overlap: %q", got[1][:20])
	}
	if !strings.HasPrefix(got[2], strings.Repeat("乙", ChunkOverlap)) {
		t.Fatalf("chunk 3 should start with chunk 2 tail overlap: %q", got[2][:20])
	}
	for i, c := range got {
		if n := utf8.RuneCountInString(c); n > ChunkMaxSize {
			t.Fatalf("chunk %d exceeds max size: %d > %d", i+1, n, ChunkMaxSize)
		}
	}
}

func TestSplitChunksHardCapOnSingleParagraph(t *testing.T) {
	// 单段 2500 字：按上限 1200 硬切为 3 块（1200/1200/100），重叠后仍不超上限
	got := SplitChunks(strings.Repeat("甲", 2500))
	if len(got) != 3 {
		t.Fatalf("expected 3 chunks, got %d", len(got))
	}
	if n := utf8.RuneCountInString(got[0]); n != ChunkMaxSize {
		t.Fatalf("first chunk should be exactly max size, got %d", n)
	}
	if n := utf8.RuneCountInString(got[2]); n != ChunkOverlap+100 {
		t.Fatalf("last chunk should be overlap(120)+tail(100)=220, got %d", n)
	}
}

func TestSplitChunksOverlapTrimsWhenNearMax(t *testing.T) {
	// 1100 + 1150 两段各自成块；第二块加 120 重叠会超上限，应缩减重叠至 50
	text := strings.Repeat("甲", 1100) + "\n\n" + strings.Repeat("乙", 1150)
	got := SplitChunks(text)
	if len(got) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(got))
	}
	if n := utf8.RuneCountInString(got[1]); n != ChunkMaxSize {
		t.Fatalf("second chunk should be capped at %d, got %d", ChunkMaxSize, n)
	}
	if !strings.HasPrefix(got[1], strings.Repeat("甲", 50)) {
		t.Fatalf("expected trimmed 50-char overlap prefix, got %q", got[1][:10])
	}
}
