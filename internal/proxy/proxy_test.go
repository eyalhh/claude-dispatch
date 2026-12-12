package proxy

import (
	"bufio"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyalhh/claude-dispatch/internal/config"
)

type captured struct {
	path, query string
	header      http.Header
	body        string
}

type fakeUpstream struct {
	srv   *httptest.Server
	calls atomic.Int32
	last  atomic.Pointer[captured]
}

func newFake(t *testing.T, handler func(w http.ResponseWriter, r *http.Request)) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		f.calls.Add(1)
		f.last.Store(&captured{path: r.URL.Path, query: r.URL.RawQuery, header: r.Header.Clone(), body: string(b)})
		if handler != nil {
			handler(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

type env struct {
	anthropic, zai *fakeUpstream
	proxy          *httptest.Server
}

func setup(t *testing.T, zaiHandler func(http.ResponseWriter, *http.Request), mutate func(*config.Config)) *env {
	t.Helper()
	t.Setenv("ZAI_API_KEY", "zai-key")
	e := &env{anthropic: newFake(t, nil), zai: newFake(t, zaiHandler)}
	yaml := fmt.Sprintf(`
default_provider: anthropic
providers:
  anthropic:
    base_url: %s
  zai:
    base_url: %s/api/anthropic
    auth: bearer
    api_key_env: ZAI_API_KEY
    strip_betas: ["oauth-*"]
routes:
  - match: "glm-*"
    provider: zai
  - match: "claude-*"
    provider: anthropic
`, e.anthropic.srv.URL, e.zai.srv.URL)
	cfg, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(cfg)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	e.proxy = httptest.NewServer(New(cfg, logger))
	t.Cleanup(e.proxy.Close)
	return e
}

func post(t *testing.T, url, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

var claudeCodeHeaders = map[string]string{
	"Authorization":     "Bearer sk-ant-oat01-SECRET",
	"X-Api-Key":         "sk-ant-api-SECRET",
	"Anthropic-Version": "2023-06-01",
	"Anthropic-Beta":    "oauth-2025-04-20, interleaved-thinking-2025-05-14",
}

func TestGLMGoesToZaiWithItsOwnKey(t *testing.T) {
	e := setup(t, nil, nil)
	body := `{"model":"glm-5.4","max_tokens":10,"messages":[]}`

	for range 2 {
		resp := post(t, e.proxy.URL+"/v1/messages?beta=true", body, claudeCodeHeaders)
		if resp.StatusCode != 200 {
			t.Fatalf("status %d", resp.StatusCode)
		}
	}

	if n := e.anthropic.calls.Load(); n != 0 {
		t.Fatalf("anthropic got %d calls, want 0", n)
	}
	got := e.zai.last.Load()
	if got.path != "/api/anthropic/v1/messages" || got.query != "beta=true" {
		t.Errorf("upstream URL = %s?%s", got.path, got.query)
	}
	if a := got.header.Get("Authorization"); a != "Bearer zai-key" {
		t.Errorf("Authorization = %q", a)
	}
	if k := got.header.Get("X-Api-Key"); k != "" {
		t.Errorf("x-api-key leaked to z.ai: %q", k)
	}
	if b := got.header.Get("Anthropic-Beta"); b != "interleaved-thinking-2025-05-14" {
		t.Errorf("anthropic-beta = %q", b)
	}
	if v := got.header.Get("Anthropic-Version"); v != "2023-06-01" {
		t.Errorf("anthropic-version = %q", v)
	}
	if got.body != body {
		t.Errorf("body changed: %s", got.body)
	}
}

func TestClaudeGoesToAnthropicUntouched(t *testing.T) {
	e := setup(t, nil, nil)
	post(t, e.proxy.URL+"/v1/messages?beta=true", `{"model":"claude-opus-5-5"}`, claudeCodeHeaders)

	if n := e.zai.calls.Load(); n != 0 {
		t.Fatalf("zai got %d calls", n)
	}
	got := e.anthropic.last.Load()
	if got.path != "/v1/messages" || got.query != "beta=true" {
		t.Errorf("upstream URL = %s?%s", got.path, got.query)
	}
	for k, v := range claudeCodeHeaders {
		if got.header.Get(k) != v {
			t.Errorf("%s = %q, want %q", k, got.header.Get(k), v)
		}
	}
}

func TestRoutingIsCaseInsensitive(t *testing.T) {
	e := setup(t, nil, nil)
	post(t, e.proxy.URL+"/v1/messages", `{"model":"GLM-5.3-Flash"}`, nil)
	if e.zai.calls.Load() != 1 {
		t.Fatal("GLM-5.3-Flash not routed to zai")
	}
}

func TestOtherEndpointsGoToDefault(t *testing.T) {
	e := setup(t, nil, nil)
	req, _ := http.NewRequest(http.MethodHead, e.proxy.URL+"/api/hello", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := e.anthropic.last.Load(); got == nil || got.path != "/api/hello" {
		t.Fatalf("HEAD /api/hello not forwarded to anthropic: %+v", got)
	}
}

func TestMissingKeyFailsOnlyThatProvider(t *testing.T) {
	e := setup(t, nil, nil)
	t.Setenv("ZAI_API_KEY", "")

	resp := post(t, e.proxy.URL+"/v1/messages", `{"model":"glm-5.4"}`, claudeCodeHeaders)
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("status %d, want 400", resp.StatusCode)
	}
	b, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(b), `"invalid_request_error"`) {
		t.Errorf("body not an Anthropic-style error: %s", b)
	}
	if e.zai.calls.Load() != 0 {
		t.Error("request reached zai without a key")
	}

	if r := post(t, e.proxy.URL+"/v1/messages", `{"model":"claude-opus-5-5"}`, claudeCodeHeaders); r.StatusCode != 200 {
		t.Errorf("anthropic route broken by missing zai key: %d", r.StatusCode)
	}
}

func TestCountTokensRoutedByModel(t *testing.T) {
	e := setup(t, nil, nil)
	post(t, e.proxy.URL+"/v1/messages/count_tokens", `{"model":"glm-5.4","messages":[]}`, nil)
	if got := e.zai.last.Load(); got == nil || got.path != "/api/anthropic/v1/messages/count_tokens" {
		t.Fatalf("count_tokens not forwarded to zai: %+v", got)
	}
}

func TestSSEStreamsIncrementally(t *testing.T) {
	release := make(chan struct{})
	e := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "event: message_start\ndata: {}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-time.After(5 * time.Second):
		}
		fmt.Fprint(w, "event: message_stop\ndata: {}\n\n")
	}, nil)

	resp := post(t, e.proxy.URL+"/v1/messages", `{"model":"glm-5.4","stream":true}`, nil)
	first := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(resp.Body).ReadString('\n')
		first <- line
	}()
	select {
	case line := <-first:
		if !strings.HasPrefix(line, "event: message_start") {
			t.Errorf("first line = %q", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("first SSE event was buffered, not streamed")
	}
	close(release)
}

func TestHealth(t *testing.T) {
	e := setup(t, nil, nil)
	resp, err := http.Get(e.proxy.URL + "/health")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health: %v %v", resp, err)
	}
	resp.Body.Close()
}
