package services

import "errors"

// 服务层哨兵错误：调用方用 errors.Is 判定。
var (
	// errEmptyContent 消息内容为空。
	errEmptyContent = errors.New("message content is empty")
	// errInvalidProvider Provider 缺少名称或 BaseURL。
	errInvalidProvider = errors.New("provider name and baseUrl are required")
	// errSkillNotFound 技能不存在。
	errSkillNotFound = errors.New("skill not found")
	// errPluginNotFound 插件不存在。
	errPluginNotFound = errors.New("plugin not found")
)
