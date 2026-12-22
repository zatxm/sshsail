package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"
)

// Only the fixed route and status are retained, never the response body.
type providerHTTPError struct {
	route  string
	status int
}

func (e *providerHTTPError) Error() string {
	return fmt.Sprintf("HTTP %d %s", e.status, e.route)
}

func (e *providerHTTPError) message() string {
	switch e.status {
	case http.StatusUnauthorized:
		switch e.route {
		case "/models":
			return "模型列表认证失败，请检查列表地址和认证设置"
		case "/responses":
			return "Responses认证失败，请检查请求格式和API密钥"
		case "/messages":
			return "Messages认证失败，请检查认证设置和API密钥"
		default:
			return "Chat Completions认证失败，请检查请求格式和API密钥"
		}
	case http.StatusTooManyRequests:
		return "请求受限，请稍后再试或检查服务额度"
	case http.StatusForbidden:
		return "访问被拒绝，请检查服务权限"
	case http.StatusNotFound:
		return "未找到服务，请检查服务地址和请求格式"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "回复超时，请稍后重试"
	}
	return "模型请求失败，请检查服务商设置"
}

func aiCancelled(err error) bool {
	var job assistantJobFailure
	return errors.Is(err, context.Canceled) || errors.As(err, &job) && strings.HasPrefix(job.Error(), "已取消")
}

// Keep untrusted transport, CLI and decoder errors out of both the UI and
// saved conversations. Only known application messages can be shown verbatim.
func aiFailureMessage(err error) string {
	var remote *providerHTTPError
	var job assistantJobFailure
	var network net.Error
	var syntax *json.SyntaxError
	switch {
	case errors.Is(err, errMissingProxy):
		return errMissingProxy.Error()
	case errors.Is(err, context.Canceled):
		return "已取消"
	case errors.As(err, &remote):
		return remote.message()
	case errors.Is(err, context.DeadlineExceeded):
		return "回复超时，请稍后重试"
	case errors.As(err, &network):
		if network.Timeout() {
			return "回复超时，请稍后重试"
		}
		return "无法连接模型服务，请检查网络和服务地址"
	case errors.As(err, &syntax), errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "模型服务返回的内容不完整或格式有误"
	case errors.As(err, &job):
		return job.Error()
	}
	if _, known := translations[err.Error()]; known {
		return err.Error()
	}
	return "操作失败，请查看日志"
}

func (a *workspace) chatFailure(err error) (string, bool) {
	message := a.tr(aiFailureMessage(err))
	var step *appStepError
	if errors.As(err, &step) {
		if step.tool == "" {
			message = a.trf("第%d步后停止 · %s", step.step, message)
		} else {
			message = a.trf("第%d步 · %s", step.step, a.tr(assistantTools[step.tool].label)) + " · " + message
		}
	}
	return message, aiCancelled(err)
}

func logAIFailure(operation string, p aiProvider, elapsed time.Duration, err error) {
	if err == nil || aiCancelled(err) {
		return
	}
	route := p.chatRoute()
	if operation == "models" {
		route = "/models"
	}
	if p.cli() {
		route = "cli"
	}
	fields := []zap.Field{zap.String("operation", operation), zap.String("route", route), zap.Int64("elapsed_ms", elapsed.Milliseconds())}
	var step *appStepError
	if errors.As(err, &step) {
		fields = append(fields, zap.Int("step", step.step), zap.String("tool", step.tool))
		err = step.cause
	}
	// Never log prompts, provider names, model IDs, arguments, URLs, or
	// arbitrary error strings: a gateway or CLI can echo credentials.
	detail := aiFailureMessage(err)
	var remote *providerHTTPError
	var dns *net.DNSError
	var syntax *json.SyntaxError
	switch {
	case errors.As(err, &remote):
		fields = append(fields, zap.Int("status", remote.status))
		detail = remote.Error()
	case errors.Is(err, context.DeadlineExceeded):
		detail = context.DeadlineExceeded.Error()
		if strings.Contains(err.Error(), "while reading body") {
			detail += " while reading body"
		} else if strings.Contains(err.Error(), "awaiting headers") {
			detail += " awaiting headers"
		}
	case errors.As(err, &dns):
		detail = "DNS lookup failed"
	case errors.As(err, &syntax):
		detail = fmt.Sprintf("invalid JSON at byte %d", syntax.Offset)
	case errors.Is(err, io.ErrUnexpectedEOF):
		detail = io.ErrUnexpectedEOF.Error()
	case errors.Is(err, io.EOF):
		detail = io.EOF.Error()
	}
	fields = append(fields, zap.String("error_type", fmt.Sprintf("%T", err)), zap.String("error", detail))
	zap.L().Warn("AI请求失败", fields...)
}
