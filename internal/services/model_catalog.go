// Package services 负责桌面配置的读取和保存。
package services

import (
	"context"
	"encoding/json"
	"fmt"

	"walle-agent/internal/provider"
)

const catalogSetting = "models.dev.catalog.v1"

// GetModelCatalog 默认仅回读本地快照，显式刷新成功后才整体替换。不会修改已保存的供应商。
func (s *ConfigService) GetModelCatalog(refresh bool) (*provider.ModelCatalog, error) {
	op, err := beginServiceOperation(s.lifecycle, context.Background())
	if err != nil {
		return nil, err
	}
	defer op.Done()
	if !refresh {
		cached, err := s.settings.Get(op.Context, catalogSetting)
		if err != nil {
			return nil, err
		}
		catalog := &provider.ModelCatalog{Providers: []provider.CatalogProvider{}}
		if cached != "" {
			if err := json.Unmarshal([]byte(cached), catalog); err != nil {
				return nil, &provider.ClassifiedError{Code: provider.ErrorInternal, Message: "模型目录缓存不可读，请重新刷新", Err: err}
			}
		}
		return catalog, nil
	}
	catalog, err := s.fetchCatalog(op.Context)
	if err != nil {
		return nil, provider.ClassifyError(err)
	}
	snapshot, err := json.Marshal(catalog)
	if err != nil {
		return nil, fmt.Errorf("编码模型目录: %w", err)
	}
	if err := s.settings.Set(op.Context, catalogSetting, string(snapshot)); err != nil {
		return nil, fmt.Errorf("保存模型目录: %w", err)
	}
	return catalog, nil
}
