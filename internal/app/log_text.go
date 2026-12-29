package app

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Zap 的 ConsoleEncoder 会把附加字段写成 JSON。保留它的表头和原子写入，
// 只在文本输出端将字段排成 key=value，不修改其他 Core 看到的原始事件。
type textCore struct {
	zapcore.Core
	compact bool
	prefix  string
}

func newTextCore(out zapcore.WriteSyncer, level zap.AtomicLevel, compact, color bool) zapcore.Core {
	cfg := zap.NewDevelopmentEncoderConfig()
	cfg.ConsoleSeparator = " "
	cfg.EncodeTime = func(t time.Time, enc zapcore.PrimitiveArrayEncoder) {
		enc.AppendString(t.Local().Format("2006-01-02 15:04:05.000"))
	}
	cfg.EncodeName = func(name string, enc zapcore.PrimitiveArrayEncoder) {
		enc.AppendString("[" + name + "]")
	}
	if color {
		cfg.EncodeLevel = func(l zapcore.Level, enc zapcore.PrimitiveArrayEncoder) {
			if level.Level() == zap.DebugLevel {
				zapcore.CapitalColorLevelEncoder(l, enc)
			} else {
				zapcore.CapitalLevelEncoder(l, enc)
			}
		}
	}
	return textCore{Core: zapcore.NewCore(zapcore.NewConsoleEncoder(cfg), out, level), compact: compact}
}

func (c textCore) With(fields []zapcore.Field) zapcore.Core {
	c.prefix += textFields(fields, c.compact)
	return c
}

func (c textCore) Check(entry zapcore.Entry, checked *zapcore.CheckedEntry) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return checked.AddCore(entry, c)
	}
	return checked
}

func (c textCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	if c.compact {
		if label := consoleLabels[entry.Message]; label != "" {
			entry.Message = label
		}
	}
	entry.Message += c.prefix + textFields(fields, c.compact)
	return c.Core.Write(entry, nil)
}

// 常见执行事件用短文案，文件和其他事件保留原始事件名以便检索。
var consoleLabels = map[string]string{
	"app.started": "应用启动", "app.stopping": "应用停止中",
	"startup.core_ready": "核心初始化完成",
	"run.started":        "开始执行", "run.finished": "执行完成", "run.cancelled": "执行已取消",
	"run.failed": "执行失败", "run.persistence_failed": "执行记录保存失败",
	"model.attempt": "模型请求", "model.retry": "模型重试", "model.failover": "切换模型",
	"tool.finished": "工具调用结束", "eino.component_error": "组件异常",
	"tool.unknown": "模型请求的工具本轮不可用，未执行",
}

func textFields(fields []zapcore.Field, compact bool) string {
	var b strings.Builder
	for _, field := range fields {
		key := field.Key
		if compact {
			switch key {
			case "conversation_id", "message_id", "logical_request_id", "source", "stack_kind", "failure_phase":
				continue
			case "error_type":
				if slices.ContainsFunc(fields, func(f zap.Field) bool { return f.Key == "error_chain" }) {
					continue
				}
			case "stop_reason":
				if field.String == "temporary_failure" {
					continue
				}
			case "cause_kind":
				if field.String == "unknown" || field.String == "http" {
					continue
				}
			case "elapsed_ms":
				key, field.Type = "elapsed", zapcore.DurationType
				field.Integer *= int64(time.Millisecond)
			case "run_id", "request_id":
				id := strings.TrimPrefix(field.String, "run-")
				field.String = id[:min(8, len(id))]
				key = strings.TrimSuffix(key, "_id")
			}
		}
		var value string
		switch field.Type {
		case zapcore.StringType:
			value = logTextValue(field.String)
		case zapcore.Int64Type, zapcore.Int32Type, zapcore.Int16Type, zapcore.Int8Type:
			value = strconv.FormatInt(field.Integer, 10)
		case zapcore.Uint64Type, zapcore.Uint32Type, zapcore.Uint16Type, zapcore.Uint8Type, zapcore.UintptrType:
			value = strconv.FormatUint(uint64(field.Integer), 10)
		case zapcore.BoolType:
			value = strconv.FormatBool(field.Integer != 0)
		case zapcore.DurationType:
			value = time.Duration(field.Integer).String()
		case zapcore.ArrayMarshalerType:
			writeTextList(&b, field)
			continue
		default:
			continue
		}
		b.WriteByte(' ')
		b.WriteString(key)
		b.WriteByte('=')
		b.WriteString(value)
	}
	return b.String()
}

// 仅异常路径有字符串数组。让 Zap 展开数组，避免依赖其私有类型。
func writeTextList(b *strings.Builder, field zap.Field) {
	enc := zapcore.NewMapObjectEncoder()
	field.AddTo(enc)
	items, _ := enc.Fields[field.Key].([]any)
	for i, item := range items {
		s, ok := item.(string)
		if !ok {
			continue
		}
		if field.Key == "stack" {
			b.WriteString("\n    at ")
			b.WriteString(strings.Map(func(r rune) rune {
				if !unicode.IsPrint(r) {
					return ' '
				}
				return r
			}, s))
			continue
		}
		if i == 0 {
			b.WriteString(" " + field.Key + "=")
		} else {
			b.WriteString(" -> ")
		}
		b.WriteString(logTextValue(s))
	}
}

func logTextValue(s string) string {
	if s == "" || strings.ContainsAny(s, "\"\\=") || strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) >= 0 {
		return strconv.Quote(s)
	}
	return s
}
