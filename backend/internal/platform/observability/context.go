package observability

import (
	"context"
	"log/slog"
	"strings"
)

type contextKey uint8

const (
	fieldsKey        contextKey = iota
	requestIDKey                = "request_id"
	correlationIDKey            = "correlation_id"
	causationIDKey              = "causation_id"
	traceIDKey                  = "trace_id"
	spanIDKey                   = "span_id"
	userIDKey                   = "user_id"
	userSourceKey               = "user_source"
	loginStageKey               = "login_stage"
	loginResultKey              = "login_stage_result"
	runIDKey                    = "run_id"
	contentScopeKey             = "content_scope"
	sseHasCursorKey             = "sse_has_cursor"
	sseEndReasonKey             = "sse_end_reason"
)

// RequestFields are stable identifiers propagated across request logs.
type RequestFields struct {
	// RequestID uniquely identifies one inbound request within the service.
	RequestID string
	// CorrelationID groups operations that belong to one distributed business interaction.
	CorrelationID string
	// CausationID identifies the command or event that directly caused this request.
	CausationID string
}

// TraceFields are W3C trace identifiers propagated into structured logs.
type TraceFields struct {
	// TraceID is the W3C trace identifier shared across the distributed trace.
	TraceID string
	// SpanID identifies the current span within the W3C trace.
	SpanID string
}

type fields struct {
	request      RequestFields
	trace        TraceFields
	userID       string
	loginStage   string
	loginResult  string
	runID        string
	contentScope string
	sseHasCursor bool
	sseEndReason string
}

// WithBlogUser 仅在验证正式作者凭据后调用，匿名会话不具有正式用户编号。
func WithBlogUser(ctx context.Context, id string) context.Context {
	current := fieldsFromContext(ctx)
	current.userID = id
	return context.WithValue(ctx, fieldsKey, current)
}

// WithLoginFailure 只附加登录阶段和该阶段的固定失败分类，不记录回调参数或错误原文。
func WithLoginFailure(ctx context.Context, stage, result string) context.Context {
	switch {
	case (stage == "callback_query" || stage == "callback_binding") && result == "invalid",
		stage == "callback_complete" && (result == "invalid" || result == "denied" || result == "exchange" || result == "unavailable"),
		stage == "old_session_cleanup" && result == "failed":
		current := fieldsFromContext(ctx)
		current.loginStage = stage
		current.loginResult = result
		return context.WithValue(ctx, fieldsKey, current)
	default:
		return ctx
	}
}

// WithAgentRun 仅在 Agent 已验证所有者且 Blog 已核对内容范围后调用。
// 标识只接受 Agent 的生成格式，不影响业务允许的标识。
func WithAgentRun(ctx context.Context, runID, contentScope string) context.Context {
	if (contentScope != "author" && contentScope != "public") || !generatedAgentRunID(runID) {
		return ctx
	}
	current := fieldsFromContext(ctx)
	current.contentScope = contentScope
	current.runID = runID
	if contentScope == "public" {
		current.userID = ""
	}
	return context.WithValue(ctx, fieldsKey, current)
}

func generatedAgentRunID(id string) bool {
	suffix, ok := strings.CutPrefix(id, "run_")
	if !ok || len(suffix) != 32 {
		return false
	}
	for i := range len(suffix) {
		b := suffix[i]
		if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
			return false
		}
	}
	return true
}

// WithAgentSSE 附加已核验订阅的游标有无和连接结束原因，不记录原始游标。
func WithAgentSSE(ctx context.Context, hasCursor bool, endReason string) context.Context {
	current := fieldsFromContext(ctx)
	if current.contentScope == "" {
		return ctx
	}
	switch endReason {
	case "upstream_eof", "client_closed", "idle_timeout", "upstream_error", "write_error", "lease_lost", "setup_failed":
		current.sseHasCursor = hasCursor
		current.sseEndReason = endReason
		return context.WithValue(ctx, fieldsKey, current)
	default:
		return ctx
	}
}

// WithRequestFields returns a context containing immutable request identifiers.
func WithRequestFields(ctx context.Context, request RequestFields) context.Context {
	current := fieldsFromContext(ctx)
	current.request = request
	return context.WithValue(ctx, fieldsKey, current)
}

// WithTraceFields returns a context containing immutable trace identifiers.
func WithTraceFields(ctx context.Context, trace TraceFields) context.Context {
	current := fieldsFromContext(ctx)
	current.trace = trace
	return context.WithValue(ctx, fieldsKey, current)
}

// ContextAttrs returns canonical slog attributes without empty values.
func ContextAttrs(ctx context.Context) []slog.Attr {
	current := fieldsFromContext(ctx)
	candidates := []slog.Attr{
		slog.String(requestIDKey, current.request.RequestID), slog.String(correlationIDKey, current.request.CorrelationID),
		slog.String(causationIDKey, current.request.CausationID), slog.String(traceIDKey, current.trace.TraceID), slog.String(spanIDKey, current.trace.SpanID),
	}
	attrs := make([]slog.Attr, 0, len(candidates))
	for _, attr := range candidates {
		if attr.Value.String() != "" && !SensitiveHTTPValue(attr.Value.String()) {
			attrs = append(attrs, attr)
		}
	}
	if current.userID != "" {
		attrs = append(attrs, slog.String(userSourceKey, "blog"), slog.String(userIDKey, current.userID))
	}
	if current.loginStage != "" {
		attrs = append(attrs, slog.String(loginStageKey, current.loginStage), slog.String(loginResultKey, current.loginResult))
	}
	if current.runID != "" {
		attrs = append(attrs, slog.String(runIDKey, current.runID))
	}
	if current.contentScope != "" {
		attrs = append(attrs, slog.String(contentScopeKey, current.contentScope))
	}
	if current.sseEndReason != "" {
		attrs = append(attrs, slog.Bool(sseHasCursorKey, current.sseHasCursor), slog.String(sseEndReasonKey, current.sseEndReason))
	}
	return attrs
}

// SensitiveHTTPValue 筛掉可能出现在请求编号、路径或客户端标识中的邮箱和凭据。
// 只影响日志，不替换 HTTP 协议传递的原值。
func SensitiveHTTPValue(value string) bool {
	lower := strings.ToLower(value)
	for _, marker := range []string{"@", "bearer", "basic ", "cookie", "password", "secret", "token", "api_key", "api-key", "apikey", "authorization"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return strings.Contains(lower, "eyj") && strings.Count(value, ".") >= 2
}

// RequestIDFromContext returns the trusted inbound request identifier when present.
func RequestIDFromContext(ctx context.Context) string {
	return fieldsFromContext(ctx).request.RequestID
}

func fieldsFromContext(ctx context.Context) fields {
	value, ok := ctx.Value(fieldsKey).(fields)
	if !ok {
		return fields{}
	}
	return value
}
