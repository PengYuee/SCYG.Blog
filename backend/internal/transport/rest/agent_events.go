package rest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/PengYuee/SCYG.Blog/backend/internal/generated/proto/scyg/agent/v1"
	"github.com/PengYuee/SCYG.Blog/backend/internal/platform/observability"
)

func (h agentHandler) events(ctx *gin.Context) {
	controller := http.NewResponseController(ctx.Writer)
	if err := controller.SetWriteDeadline(time.Now().Add(2*h.ReadyTimeout + h.IdleTimeout)); err != nil {
		WriteAgentProblem(ctx, 500, "无法建立事件订阅", "")
		return
	}
	id := agentID(ctx)
	if id == "" {
		return
	}
	var cursor *string
	if values, exists := ctx.Request.Header["Last-Event-Id"]; exists {
		value := ""
		if len(values) == 1 {
			value = values[0]
		}
		if len(value) < 1 || len(value) > 256 {
			agentBadRequest(ctx)
			return
		}
		for i := range len(value) {
			if value[i] > 127 {
				agentBadRequest(ctx)
				return
			}
		}
		cursor = &value
	}
	user := agentUser(ctx)
	if !h.publicRate(ctx, "read", false) {
		return
	}
	run, err := h.Client.GetRun(ctx.Request.Context(), &pb.GetRunRequest{UserId: user, ContentScope: agentScope(ctx), RunId: id})
	if err != nil {
		agentFailure(ctx, err)
		return
	}
	if !agentAuthorized(ctx, run) {
		return
	}
	endReason := h.streamEvents(ctx, controller, user, id, cursor)
	// 只有 handler 读取退出结果和更新请求上下文；后台协程不接触日志字段。
	accessContext := agentRunAccessContext(ctx.Request.Context(), run)
	ctx.Request = ctx.Request.WithContext(observability.WithAgentSSE(accessContext, cursor != nil, endReason))
}

func (h agentHandler) streamEvents(ctx *gin.Context, controller *http.ResponseController, user, id string, cursor *string) string {
	requestContext := ctx.Request.Context()
	streamContext, cancel := context.WithCancel(requestContext)
	defer cancel()
	var leaseLost atomic.Bool
	// 子订阅取消还可能来自租约或就绪计时器，不能单凭子上下文判断客户端断开。
	connectionEnd := func(other string) string {
		if leaseLost.Load() {
			return "lease_lost"
		}
		if requestContext.Err() != nil {
			return "client_closed"
		}
		return other
	}
	if agentScope(ctx) == pb.ContentScope_CONTENT_SCOPE_PUBLIC {
		lease, acquired, acquireErr := h.Public.Control.Acquire(streamContext, id)
		if acquireErr != nil {
			WriteAgentProblem(ctx, 503, "公共搜索暂不可用", "public_search_unavailable")
			return connectionEnd("setup_failed")
		}
		if !acquired {
			WriteAgentProblem(ctx, 429, "此 Run 的事件连接已达上限", "connection_limit")
			return connectionEnd("setup_failed")
		}
		defer lease.Release()
		renewContext, stopRenew := context.WithCancel(streamContext)
		renewDone := make(chan struct{})
		defer func() { stopRenew(); <-renewDone }()
		go func() {
			defer close(renewDone)
			ticker := time.NewTicker(h.Public.Config.LeaseRenewInterval())
			defer ticker.Stop()
			for {
				select {
				case <-renewContext.Done():
					return
				case <-ticker.C:
					valid, renewErr := lease.Renew(renewContext)
					if renewErr != nil || !valid {
						leaseLost.Store(true)
						cancel()
						return
					}
				}
			}
		}()
	}
	timer := time.AfterFunc(h.ReadyTimeout, cancel)
	stream, err := h.Client.StreamRunEvents(streamContext, &pb.StreamRunEventsRequest{UserId: user, ContentScope: agentScope(ctx), RunId: id, AfterEventId: cursor})
	if err != nil {
		if !timer.Stop() && requestContext.Err() == nil {
			err = status.Error(codes.DeadlineExceeded, "subscription timeout")
		}
		if leaseLost.Load() {
			WriteAgentProblem(ctx, 503, "事件连接租约已失效", "public_search_unavailable")
			return "lease_lost"
		}
		agentFailure(ctx, err)
		return connectionEnd("setup_failed")
	}
	headers, err := stream.Header()
	if err == nil {
		ready := headers.Get("scyg-subscription-ready")
		if len(ready) != 1 || ready[0] != "1" {
			// Header may report nil headers and nil error on a trailers-only failure.
			_, terminal := stream.Recv()
			if terminal != nil {
				err = terminal
			} else {
				err = status.Error(codes.Internal, "missing subscription readiness")
			}
		}
	}
	stopped := timer.Stop()
	if !stopped && requestContext.Err() == nil {
		err = status.Error(codes.DeadlineExceeded, "subscription timeout")
	}
	if leaseLost.Load() {
		WriteAgentProblem(ctx, 503, "事件连接租约已失效", "public_search_unavailable")
		return "lease_lost"
	}
	if err != nil {
		agentFailure(ctx, err)
		return connectionEnd("setup_failed")
	}
	ctx.Header("Content-Type", "text/event-stream")
	ctx.Header("Cache-Control", "no-cache")
	ctx.Header("X-Accel-Buffering", "no")
	ctx.Status(http.StatusOK)
	if err := controller.SetWriteDeadline(time.Now().Add(h.IdleTimeout)); err != nil {
		return "write_error"
	}
	if err := controller.Flush(); err != nil {
		return "write_error"
	}
	type received struct {
		frame *pb.RunEventFrame
		err   error
		at    time.Time
	}
	frames := make(chan received)
	go func() {
		for {
			frame, err := stream.Recv()
			at := time.Now()
			select {
			case frames <- received{frame, err, at}:
			case <-streamContext.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	idle := time.NewTimer(h.IdleTimeout)
	defer idle.Stop()
	for {
		select {
		case <-streamContext.Done():
			return connectionEnd("upstream_error")
		case <-idle.C:
			return connectionEnd("idle_timeout")
		case item := <-frames:
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					return connectionEnd("upstream_eof")
				}
				return connectionEnd("upstream_error")
			}
			remaining := h.IdleTimeout - time.Since(item.at)
			if remaining <= 0 {
				return connectionEnd("idle_timeout")
			}
			if !idle.Stop() {
				select {
				case <-idle.C:
				default:
				}
			}
			idle.Reset(remaining)
			if controller.SetWriteDeadline(time.Now().Add(h.IdleTimeout)) != nil {
				return "write_error"
			}
			if _, err := ctx.Writer.Write(item.frame.Frame); err != nil {
				return "write_error"
			}
			if controller.Flush() != nil {
				return "write_error"
			}
		}
	}
}
