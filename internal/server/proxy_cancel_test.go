package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agy-byom/internal/auth"
	"agy-byom/internal/config"
	"agy-byom/internal/protocol"
	"agy-byom/internal/router"
	"agy-byom/internal/telemetry"
)

type cancelMockRoundTripper func(*http.Request) (*http.Response, error)

func (f cancelMockRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type cancelOnReadBody struct {
	cancel func()
	err    error
}

func (b *cancelOnReadBody) Read(_ []byte) (int, error) {
	if b.cancel != nil {
		b.cancel()
	}
	return 0, b.err
}

func (b *cancelOnReadBody) Close() error { return nil }

func newCancelTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	store, err := config.NewStore(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return New(store, telemetry.NewStore(filepath.Join(dir, "data")))
}

func simpleGeminiReq() *protocol.GeminiRequest {
	return &protocol.GeminiRequest{
		Contents: []protocol.GeminiContent{{
			Role:  "user",
			Parts: []protocol.GeminiPart{{Text: "ping"}},
		}},
	}
}

func TestExecuteOpenAITargetCancelInRetryBackoffReturns499(t *testing.T) {
	for _, tc := range []struct {
		name       string
		makeCtx    func() (context.Context, context.CancelFunc)
		wantStatus int
		wantErr    error
	}{
		{
			name:       "canceled",
			makeCtx:    func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
			wantStatus: statusClientClosedRequest,
			wantErr:    context.Canceled,
		},
		{
			name: "deadline exceeded",
			makeCtx: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			},
			wantStatus: http.StatusGatewayTimeout,
			wantErr:    context.DeadlineExceeded,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := newCancelTestServer(t)
			ctx, cancel := tc.makeCtx()
			defer cancel()

			srv.httpClient = &http.Client{
				Transport: cancelMockRoundTripper(func(r *http.Request) (*http.Response, error) {
					cancel()
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Body:       io.NopCloser(strings.NewReader("try again")),
						Header:     make(http.Header),
						Request:    r,
					}, nil
				}),
			}

			cfg := srv.store.Get()
			cfg.Guardrails.MaxRetries = 1
			target := router.ResolvedTarget{
				Ref: "openai/m",
				Provider: config.ProviderConfig{
					ID:       "openai",
					API:      "openai-compatible",
					BaseURL:  "https://api.example.test/v1",
					AuthType: "bearer",
					APIKey:   config.NewSecret("sk-test"),
				},
				Model: config.ModelConfig{ID: "m", Enabled: true, ContextWindow: 100000, MaxTokens: 1024},
			}

			rec := httptest.NewRecorder()
			status, _, _, err := srv.executeOpenAITarget(ctx, rec, cfg, simpleGeminiReq(), target, false, false, nil)
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d (err=%v)", status, tc.wantStatus, err)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestExecuteResponsesOnceContextErrorReturnsContextStatus(t *testing.T) {
	for _, isSIWC := range []bool{false, true} {
		label := "non-siwc"
		if isSIWC {
			label = "siwc"
		}
		for _, tc := range []struct {
			name       string
			makeCtx    func() (context.Context, context.CancelFunc)
			wantStatus int
			wantErr    error
		}{
			{
				name:       "canceled",
				makeCtx:    func() (context.Context, context.CancelFunc) { return context.WithCancel(context.Background()) },
				wantStatus: statusClientClosedRequest,
				wantErr:    context.Canceled,
			},
			{
				name: "deadline exceeded",
				makeCtx: func() (context.Context, context.CancelFunc) {
					return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
				},
				wantStatus: http.StatusGatewayTimeout,
				wantErr:    context.DeadlineExceeded,
			},
		} {
			t.Run(label+"/"+tc.name, func(t *testing.T) {
				srv := newCancelTestServer(t)
				if isSIWC {
					srv.siwc.SetResourceURLForTest("https://chatgpt.example.test/backend-api/wham")
				}
				ctx, cancel := tc.makeCtx()
				defer cancel()

				srv.httpClient = &http.Client{
					Transport: cancelMockRoundTripper(func(r *http.Request) (*http.Response, error) {
						cancel()
						return nil, ctx.Err()
					}),
				}

				cfg := srv.store.Get()
				cfg.Guardrails.MaxRetries = 0
				target := router.ResolvedTarget{
					Ref: "resp/m",
					Provider: config.ProviderConfig{
						ID:       "resp",
						API:      "openai-responses",
						BaseURL:  "https://api.example.test/v1",
						AuthType: "bearer",
						APIKey:   config.NewSecret("sk-test"),
					},
					Model: config.ModelConfig{ID: "m", Enabled: true, ContextWindow: 100000, MaxTokens: 1024},
				}
				ti := auth.TokenInfo{
					AccessToken: "at_test",
					AuthMode:    auth.AuthModeSIWC,
				}

				rec := httptest.NewRecorder()
				status, _, _, err := srv.executeResponsesOnce(ctx, rec, cfg, simpleGeminiReq(), target, false, false, ti, isSIWC, 10, nil)
				if status != tc.wantStatus {
					t.Fatalf("status = %d, want %d (err=%v)", status, tc.wantStatus, err)
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			})
		}
	}
}

func TestExecuteResponsesOnceErrorBodyUsesParsedMessage(t *testing.T) {
	srv := newCancelTestServer(t)
	longPad := strings.Repeat("x", 500)
	rawEnvelope := `{"error":{"message":"invalid tool schema for call","type":"invalid_request_error","detail":"` + longPad + `"}}`

	srv.httpClient = &http.Client{
		Transport: cancelMockRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusBadRequest,
				Body:       io.NopCloser(strings.NewReader(rawEnvelope)),
				Header:     make(http.Header),
				Request:    r,
			}, nil
		}),
	}

	cfg := srv.store.Get()
	target := router.ResolvedTarget{
		Ref: "resp/m",
		Provider: config.ProviderConfig{
			ID:       "resp",
			API:      "openai-responses",
			BaseURL:  "https://api.example.test/v1",
			AuthType: "bearer",
			APIKey:   config.NewSecret("sk-test"),
		},
		Model: config.ModelConfig{ID: "m", Enabled: true, ContextWindow: 100000, MaxTokens: 1024},
	}

	rec := httptest.NewRecorder()
	status, _, _, err := srv.executeResponsesOnce(context.Background(), rec, cfg, simpleGeminiReq(), target, false, false, auth.TokenInfo{}, false, 10, nil)
	if status != http.StatusBadRequest || err == nil {
		t.Fatalf("expected 400 error, got status=%d err=%v", status, err)
	}
	if !strings.Contains(err.Error(), "upstream resp HTTP 400: invalid tool schema for call") {
		t.Fatalf("expected parsed error message, got %q", err.Error())
	}
	if strings.Contains(err.Error(), `{"error"`) {
		t.Fatalf("raw JSON envelope must not leak into error message, got %q", err.Error())
	}

	// SIWC path must still return clean *accountUpstreamFailure via FormatSIWCError.
	srv.siwc.SetResourceURLForTest("https://chatgpt.example.test/backend-api/wham")
	srv.httpClient = &http.Client{
		Transport: cancelMockRoundTripper(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"usage_limit_reached","message":"limit hit"}}`)),
				Header:     http.Header{"Retry-After": []string{"30"}},
				Request:    r,
			}, nil
		}),
	}
	status, _, _, err = srv.executeResponsesOnce(context.Background(), httptest.NewRecorder(), cfg, simpleGeminiReq(), target, false, false, auth.TokenInfo{AccessToken: "at", AuthMode: auth.AuthModeSIWC}, true, 10, nil)
	if status != http.StatusTooManyRequests {
		t.Fatalf("siwc status = %d, want 429", status)
	}
	var af *accountUpstreamFailure
	if !errors.As(err, &af) || af.RetryAfter != "30" || af.Status != http.StatusTooManyRequests {
		t.Fatalf("expected accountUpstreamFailure with Retry-After=30, got %#v (%v)", af, err)
	}
}

func TestExecuteKiroTargetCancelReturns499(t *testing.T) {
	oldAuthFor := kiroAuthFor
	defer func() { kiroAuthFor = oldAuthFor }()
	kiroAuthFor = func(_ context.Context, _ string, _ bool) (auth.KiroAuth, error) {
		return auth.KiroAuth{Token: "tok", Profile: "prof", Region: "us-east-1"}, nil
	}

	target := router.ResolvedTarget{
		Ref:      "kiro/claude-test",
		Provider: config.ProviderConfig{ID: "kiro", API: "kiro"},
		Model:    config.ModelConfig{ID: "claude-test", ContextWindow: 100000, MaxTokens: 1024},
	}

	t.Run("send error on canceled context", func(t *testing.T) {
		srv := newCancelTestServer(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		srv.httpClient = &http.Client{
			Transport: cancelMockRoundTripper(func(r *http.Request) (*http.Response, error) {
				cancel()
				return nil, context.Canceled
			}),
		}

		status, _, _, err := srv.executeKiroTarget(ctx, httptest.NewRecorder(), simpleGeminiReq(), target, false, false, nil)
		if status != statusClientClosedRequest {
			t.Fatalf("status = %d, want %d (err=%v)", status, statusClientClosedRequest, err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("unary stream read error on canceled context", func(t *testing.T) {
		srv := newCancelTestServer(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		srv.httpClient = &http.Client{
			Transport: cancelMockRoundTripper(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       &cancelOnReadBody{cancel: cancel, err: context.Canceled},
					Header:     make(http.Header),
					Request:    r,
				}, nil
			}),
		}

		status, _, _, err := srv.executeKiroTarget(ctx, httptest.NewRecorder(), simpleGeminiReq(), target, false, false, nil)
		if status != statusClientClosedRequest {
			t.Fatalf("status = %d, want %d (err=%v)", status, statusClientClosedRequest, err)
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})
}

func TestHandleGeminiProxyCanceledBeforeFirstAttempt(t *testing.T) {
	for _, tc := range []struct {
		name       string
		makeCtx    func() (context.Context, context.CancelFunc)
		wantStatus int
		wantClass  string
	}{
		{
			name: "canceled returns 499",
			makeCtx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
			wantStatus: statusClientClosedRequest,
			wantClass:  "CANCELED",
		},
		{
			name: "deadline exceeded returns 504",
			makeCtx: func() (context.Context, context.CancelFunc) {
				return context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
			},
			wantStatus: http.StatusGatewayTimeout,
			wantClass:  "TIMEOUT",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var upstreamCalls atomic.Int64
			dir := t.TempDir()
			store, err := config.NewStore(filepath.Join(dir, "config.json"))
			if err != nil {
				t.Fatalf("NewStore: %v", err)
			}
			cfg := store.Get()
			cfg.Providers = []config.ProviderConfig{{
				ID:       "p1",
				Name:     "p1",
				Enabled:  true,
				API:      "openai-compatible",
				BaseURL:  "https://api.example.test/v1",
				AuthType: "bearer",
				APIKey:   config.NewSecret("sk-p1"),
				Models: []config.ModelConfig{{
					ID: "m1", Alias: "m1", Name: "m1", Enabled: true,
					Inputs: []string{"text"}, ContextWindow: 100000, MaxTokens: 1024,
				}},
			}}
			if err := store.Save(cfg); err != nil {
				t.Fatalf("Save: %v", err)
			}
			srv := New(store, telemetry.NewStore(filepath.Join(dir, "data")))
			srv.httpClient = &http.Client{
				Transport: cancelMockRoundTripper(func(r *http.Request) (*http.Response, error) {
					upstreamCalls.Add(1)
					return nil, errors.New("must not reach upstream")
				}),
			}

			ctx, cancel := tc.makeCtx()
			defer cancel()

			req := httptest.NewRequest(http.MethodPost, "/v1beta/models/m1:generateContent",
				strings.NewReader(`{"contents":[{"role":"user","parts":[{"text":"ping"}]}]}`)).WithContext(ctx)
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)

			if upstreamCalls.Load() != 0 {
				t.Fatalf("expected 0 upstream calls when context already done, got %d", upstreamCalls.Load())
			}
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var envelope struct {
				Error struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
					Status  string `json:"status"`
				} `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("unmarshal error body: %v (%s)", err, rec.Body.String())
			}
			if envelope.Error.Code != tc.wantStatus {
				t.Fatalf("error.code = %d, want %d", envelope.Error.Code, tc.wantStatus)
			}
			if !strings.Contains(envelope.Error.Message, tc.wantClass) {
				t.Fatalf("error.message = %q, want class %q", envelope.Error.Message, tc.wantClass)
			}
			if strings.Contains(envelope.Error.Message, "all upstream targets failed") {
				t.Fatalf("error.message must not fall back to generic message: %q", envelope.Error.Message)
			}
		})
	}
}
