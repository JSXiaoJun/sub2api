//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// errUpstreamResetForUsageTest 模拟上游连接在流尾被重置（客户端断开或上游断流）时的读错误。
var errUpstreamResetForUsageTest = errors.New("read tcp: connection reset by peer")

// upstreamStreamCloser 返回一个会"读着读着出错"的流式响应：先把 body 全部交付，
// 再按 ctx 取消或固定错误返回读失败，用来模拟客户端断开后连接被取消、或上游断流。
type upstreamStreamCloser struct {
	body     []byte
	ctx      context.Context
	readErr  error
	finished bool
}

func (r *upstreamStreamCloser) Read(p []byte) (int, error) {
	if !r.finished && len(r.body) > 0 {
		n := copy(p, r.body)
		r.body = r.body[n:]
		return n, nil
	}
	if r.readErr != nil {
		return 0, r.readErr
	}
	if r.ctx != nil && r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	// 没有取消信号时按正常 EOF 结束。
	return 0, io.EOF
}

func (r *upstreamStreamCloser) Close() error { return nil }

func runResponsesChatFallbackStreamScan(
	t *testing.T,
	upstreamPayload string,
	clientGone bool,
	readErr error,
) (*OpenAIForwardResult, error) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	body := []byte(`{"model":"gpt-5.4","input":"hello","stream":true}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	// 创建一个"已断开"的客户端：ctx 取消，且 W 写失败，模拟 new-api 在流尾前
	// 断开连接（超时、重试、用户取消）。
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body)).WithContext(ctx)
	c.Request.Header.Set("Content-Type", "application/json")

	if clientGone {
		c.Writer = &failWriteResponseWriter{ResponseWriter: c.Writer}
		cancel()
	}

	stream := &upstreamStreamCloser{body: []byte(upstreamPayload), readErr: readErr}
	if clientGone {
		stream.ctx = ctx
	}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_fallback_usage"}},
		Body:       stream,
	}}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}
	return svc.forwardResponsesViaRawChatCompletions(context.Background(), c, forceChatResponsesFallbackAccount(), body, time.Now())
}

// Scenario: 上游发完 finish_reason 后既没有 usage chunk 也没有 [DONE] 就结束，
// 客户端在线。上游已按 token 计费，usage 也已在中间 chunk 里给过——此时必须结算，
// 不能把整条请求当 stream usage incomplete 丢弃。
func TestForwardResponses_ChatFallbackBillsUsageWhenUpstreamOmitsDoneSentinel(t *testing.T) {
	payload := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":120,\"completion_tokens\":30,\"total_tokens\":150}}\n\n"

	result, err := runResponsesChatFallbackStreamScan(t, payload, false, errUpstreamResetForUsageTest)
	require.NoError(t, err, "上游已收尾且给出 usage 时不得报 usage-incomplete")
	require.NotNil(t, result)
	require.Equal(t, 120, result.Usage.InputTokens)
	require.Equal(t, 30, result.Usage.OutputTokens)
}

// Scenario: 上游只有 content 和 finish_reason，完全没有 usage 字段。这是"上游不实现
// include_usage"的正常流，不能当成截断。
func TestForwardResponses_ChatFallbackAcceptsFinishReasonWithoutUsage(t *testing.T) {
	payload := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n"

	result, err := runResponsesChatFallbackStreamScan(t, payload, false, errUpstreamResetForUsageTest)
	require.NoError(t, err)
	require.NotNil(t, result)
}

// Scenario: 上游中途截断（没有任何收尾信号、没有 usage），必须保持 usage-incomplete，
// 不能把截断伪装成正常完成。
func TestForwardResponses_ChatFallbackKeepsErrorWhenUpstreamTruncatesMidGeneration(t *testing.T) {
	payload := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"partial\"},\"finish_reason\":null}]}\n\n"

	result, err := runResponsesChatFallbackStreamScan(t, payload, false, errUpstreamResetForUsageTest)
	require.ErrorContains(t, err, "stream usage incomplete")
	require.NotNil(t, result)
}

// Scenario: 客户端已断开（请求 ctx 被取消），但上游已经把 finish_reason 发完。
// 上游的生成已完成并计费，此时必须按已观察的 usage 结算，而不是丢账。
func TestForwardResponses_ChatFallbackBillsAfterClientDisconnectWhenUpstreamFinished(t *testing.T) {
	payload := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":200,\"completion_tokens\":50,\"total_tokens\":250}}\n\n"

	result, err := runResponsesChatFallbackStreamScan(t, payload, true, errUpstreamResetForUsageTest)
	require.NoError(t, err, "客户端断开但上游已收尾时必须按已观察 usage 结算")
	require.NotNil(t, result)
	require.Equal(t, 200, result.Usage.InputTokens)
	require.Equal(t, 50, result.Usage.OutputTokens)
}
