package rag

import (
	"strings"
	"unicode/utf8"
)

// 分块参数（设计 D3）：段落聚合目标 800 字、相邻块尾部重叠 120 字、单块上限 1200 字。
// 目标为软约束（单段超长不拆到目标以下），上限为硬约束（含重叠后仍不超）。
const (
	ChunkTargetSize = 800
	ChunkOverlap    = 120
	ChunkMaxSize    = 1200
)

// SplitChunks 把纯文本切为检索块：空行分段 → 超长段硬切 → 相邻段聚合至目标长度 → 尾部重叠。
// 纯函数、零依赖；空文本返回 nil。
func SplitChunks(text string) []string {
	paras := splitParagraphs(text)
	if len(paras) == 0 {
		return nil
	}
	pieces := make([]string, 0, len(paras))
	for _, p := range paras {
		pieces = append(pieces, hardSplit(p, ChunkMaxSize)...)
	}
	return applyOverlap(mergePieces(pieces, ChunkTargetSize), ChunkOverlap)
}

// splitParagraphs 空行分段：连续非空行聚为一段（段内以 \n 连接），纯空白文本返回空。
func splitParagraphs(text string) []string {
	var paras []string
	var cur []string
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				paras = append(paras, strings.Join(cur, "\n"))
				cur = nil
			}
			continue
		}
		cur = append(cur, line)
	}
	if len(cur) > 0 {
		paras = append(paras, strings.Join(cur, "\n"))
	}
	return paras
}

// hardSplit 把超过 max 字的段落按上限硬切，保证单块不超上限。
func hardSplit(p string, max int) []string {
	runes := []rune(p)
	if len(runes) <= max {
		return []string{p}
	}
	out := make([]string, 0, (len(runes)+max-1)/max)
	for start := 0; start < len(runes); start += max {
		end := start + max
		if end > len(runes) {
			end = len(runes)
		}
		out = append(out, string(runes[start:end]))
	}
	return out
}

// mergePieces 相邻段贪心聚合：加入当前块会超过目标长度即新起一块。
func mergePieces(pieces []string, target int) []string {
	var chunks []string
	var cur []string
	curLen := 0
	for _, p := range pieces {
		plen := utf8.RuneCountInString(p)
		extra := plen
		if len(cur) > 0 {
			extra++ // 段间以 \n 连接
		}
		if len(cur) > 0 && curLen+extra > target {
			chunks = append(chunks, strings.Join(cur, "\n"))
			cur, curLen = []string{p}, plen
			continue
		}
		cur = append(cur, p)
		curLen += extra
	}
	if len(cur) > 0 {
		chunks = append(chunks, strings.Join(cur, "\n"))
	}
	return chunks
}

// applyOverlap 尾部重叠：后一块前缀取前一块尾部 overlap 字（提升跨块检索召回）。
// 重叠后仍受单块上限约束：空间不足时缩减重叠，后块已含该前缀则跳过。
func applyOverlap(chunks []string, overlap int) []string {
	if overlap <= 0 || len(chunks) < 2 {
		return chunks
	}
	out := make([]string, len(chunks))
	copy(out, chunks)
	for i := 1; i < len(out); i++ {
		room := ChunkMaxSize - utf8.RuneCountInString(out[i])
		n := overlap
		if n > room {
			n = room
		}
		if n <= 0 {
			continue
		}
		prev := []rune(out[i-1])
		if n > len(prev) {
			n = len(prev)
		}
		tail := string(prev[len(prev)-n:])
		if strings.HasPrefix(out[i], tail) {
			continue
		}
		out[i] = tail + out[i]
	}
	return out
}
