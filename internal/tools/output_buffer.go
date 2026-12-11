package tools

import "bytes"

// BoundedBuffer 在收集阶段限制子进程输出，超额数据仍按完整写入长度返回以继续排空。
type BoundedBuffer struct {
	limit     int
	buffer    bytes.Buffer
	truncated bool
}

// NewBoundedBuffer 创建最多保留 limit 字节的输出缓冲。
func NewBoundedBuffer(limit int) *BoundedBuffer {
	if limit < 0 {
		limit = 0
	}
	return &BoundedBuffer{limit: limit}
}

// Write 只保留剩余容量内的前缀，并向生产者报告完整写入以避免短写错误。
func (b *BoundedBuffer) Write(p []byte) (int, error) {
	original := len(p)
	remaining := b.limit - b.buffer.Len()
	if remaining <= 0 {
		if original > 0 {
			b.truncated = true
		}
		return original, nil
	}
	if len(p) > remaining {
		b.truncated = true
		p = p[:remaining]
	}
	_, err := b.buffer.Write(p)
	return original, err
}

// Len 返回当前保留的字节数。
func (b *BoundedBuffer) Len() int { return b.buffer.Len() }

// Truncated 报告是否曾丢弃超出容量的输入。
func (b *BoundedBuffer) Truncated() bool { return b.truncated }

// String 返回保留的输出前缀。
func (b *BoundedBuffer) String() string { return b.buffer.String() }
