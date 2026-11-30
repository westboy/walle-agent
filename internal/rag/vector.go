// Package rag 实现 RAG 知识库核心：
// 文档解析（TXT/MD/代码/PDF）→ 分块 → 嵌入（OpenAI 兼容 /embeddings）→
// SQLite BLOB 存储 + Go 暴力余弦检索 → 引用溯源（Citation）。
// 设计决策 D1/D3/D4 见 docs/m5-knowledge.md。
package rag

import (
	"fmt"
	"math"
)

// EncodeFloat32 把 float64 向量编码为 float32 小端 BLOB（存储层约定，D1）。
func EncodeFloat32(v []float64) []byte {
	out := make([]byte, len(v)*4)
	for i, f := range v {
		bits := math.Float32bits(float32(f))
		out[i*4] = byte(bits)
		out[i*4+1] = byte(bits >> 8)
		out[i*4+2] = byte(bits >> 16)
		out[i*4+3] = byte(bits >> 24)
	}
	return out
}

// DecodeFloat32 解码 float32 小端 BLOB 为 float64 向量；长度非 4 的倍数视为损坏数据。
func DecodeFloat32(b []byte) ([]float64, error) {
	if len(b)%4 != 0 {
		return nil, fmt.Errorf("%w: BLOB 长度 %d 不是 4 的倍数", ErrCorruptEmbedding, len(b))
	}
	out := make([]float64, len(b)/4)
	for i := range out {
		bits := uint32(b[i*4]) | uint32(b[i*4+1])<<8 | uint32(b[i*4+2])<<16 | uint32(b[i*4+3])<<24
		out[i] = float64(math.Float32frombits(bits))
	}
	return out, nil
}

// Cosine 计算余弦相似度（[-1,1]）。
// 零向量或维度不一致返回 0：语义上"无法比较"，且调用方不得因此崩溃。
func Cosine(a, b []float64) float64 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}
