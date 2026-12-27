// Package observability provides structured logging, metrics, tracing lifecycle, and health contracts.
package observability

import (
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
)

const (
	errorKey     = "error"
	serviceKey   = "service_name"
	versionKey   = "service_version"
	messageKey   = "message"
	logTypeKey   = "log_type"
	timestampKey = "timestamp"

	// 空组名让 message 和 log_type 同处 JSON 顶层。
	inlineGroupKey = ""

	// AccessMessage 是 HTTP 访问记录的事件名，与异常等应用事件分开。
	AccessMessage = "http.request"
)

// OptionsError reports an invalid observability constructor option.
type OptionsError struct {
	field string
	rule  string
}

// Error returns a value-free option validation description.
func (err *OptionsError) Error() string {
	return fmt.Sprintf("observability option %s: %s", err.field, err.rule)
}

// Field returns the invalid option name.
func (err *OptionsError) Field() string { return err.field }

// LoggerOptions selects a handler without mutating slog's global logger.
type LoggerOptions struct {
	// Writer receives complete structured records.
	Writer io.Writer
	// Environment selects development, test, or production formatting.
	Environment string
	// Level selects debug, info, warn, or error threshold.
	Level string
}

// NewLogger constructs the service's only logger after validating every option.
func NewLogger(options LoggerOptions) (*slog.Logger, error) {
	if writerIsNil(options.Writer) {
		return nil, &OptionsError{field: "writer", rule: "must not be nil"}
	}
	if options.Environment != "development" && options.Environment != "test" && options.Environment != "production" {
		return nil, &OptionsError{field: "environment", rule: "must be development, test, or production"}
	}
	level, err := parseLevel(options.Level)
	if err != nil {
		return nil, err
	}
	if options.Environment == "production" {
		return slog.New(jsonHandler(options.Writer, level)), nil
	}
	return slog.New(slog.NewTextHandler(options.Writer, &slog.HandlerOptions{Level: level, ReplaceAttr: redactAttr})), nil
}

// AccessLogger 仅供 HTTP 访问中间件使用；后台错误等自由文本不进入本机文件。
func AccessLogger(console *slog.Logger, file io.Writer, level string) (*slog.Logger, error) {
	threshold, err := parseLevel(level)
	if err != nil {
		return nil, err
	}
	return slog.New(slog.NewMultiHandler(console.Handler(), jsonHandler(file, threshold))), nil
}

func jsonHandler(writer io.Writer, level slog.Level) slog.Handler {
	handler := slog.NewJSONHandler(writer, &slog.HandlerOptions{Level: level, ReplaceAttr: jsonAttr})
	attrs := []slog.Attr{slog.String(serviceKey, "blog-backend")}
	version, err := executableVersion()
	if err != nil {
		// 仍输出日志，采集端会拒收缺少版本的记录；不以日志可用性阻塞服务。
		slog.New(handler).Error("无法取得 API 构建版本，日志将无法采集")
	} else {
		attrs = append(attrs, slog.String(versionKey, version))
	}
	return handler.WithAttrs(attrs)
}

func jsonAttr(groups []string, attr slog.Attr) slog.Attr {
	if len(groups) == 0 {
		switch attr.Key {
		case slog.TimeKey:
			if attr.Value.Kind() == slog.KindTime {
				return slog.String(timestampKey, attr.Value.Time().UTC().Format("2006-01-02T15:04:05.000Z"))
			}
		case slog.MessageKey:
			kind := "application"
			if attr.Value.String() == AccessMessage {
				kind = "access"
			}
			return slog.Group(inlineGroupKey, slog.String(messageKey, attr.Value.String()), slog.String(logTypeKey, kind))
		}
	}
	return redactAttr(groups, attr)
}

func writerIsNil(writer io.Writer) bool {
	if writer == nil {
		return true
	}
	// An interface can be non-nil while holding a nil pointer-like dynamic value.
	value := reflect.ValueOf(writer)
	kind := value.Kind()
	nilable := kind == reflect.Chan || kind == reflect.Func || kind == reflect.Interface || kind == reflect.Map || kind == reflect.Pointer || kind == reflect.Slice
	return nilable && value.IsNil()
}

func parseLevel(value string) (slog.Level, error) {
	switch value {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, &OptionsError{field: "level", rule: "must be debug, info, warn, or error"}
	}
}

func redactAttr(_ []string, attr slog.Attr) slog.Attr {
	lowered := strings.ToLower(attr.Key)
	if strings.Contains(lowered, "password") || strings.Contains(lowered, "secret") || strings.Contains(lowered, "authorization") || strings.Contains(lowered, "dsn") {
		attr.Value = slog.StringValue("[REDACTED]")
		return attr
	}
	if attr.Value.Kind() == slog.KindString {
		attr.Value = slog.StringValue(redactText(attr.Value.String()))
	}
	if attr.Value.Kind() == slog.KindAny {
		if err, ok := attr.Value.Any().(error); ok {
			attr.Value = slog.StringValue(redactText(err.Error()))
		}
	}
	return attr
}

func redactText(value string) string {
	lowered := strings.ToLower(value)
	if strings.Contains(lowered, "secret") || strings.Contains(lowered, "password") || strings.Contains(lowered, "postgres://") || strings.Contains(lowered, "postgresql://") {
		return "[REDACTED]"
	}
	return value
}

// Error returns the standard error attribute; nil is serialized safely.
func Error(err error) slog.Attr {
	if err == nil {
		return slog.String(errorKey, "<nil>")
	}
	return slog.String(errorKey, redactText(err.Error()))
}
