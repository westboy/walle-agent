package rag

import (
	"context"
	"fmt"

	"walle-agent/internal/storage"
)

// Document 返回文档元信息，不加载分块正文。
func (s *Store) Document(ctx context.Context, id string) (*storage.Document, error) {
	document, err := s.docRepo.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("读取文档: %w", err)
	}
	return document, nil
}
