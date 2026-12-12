// Package proxy routes Anthropic Messages API requests to a provider chosen
// by the request's "model" field.
package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"os"
	"path"
	"strings"
	"time"

	"github.com/eyalhh/claude-dispatch/internal/config"
)

// Anthropic caps request bodies at 32 MB; leave headroom.
const maxBodyBytes = 64 << 20

type ctxKey struct{}

type upstream struct {
	name string
	cfg  *config.Provider
	rp   *httputil.ReverseProxy
}

type Server struct {
	cfg       *config.Config
	upstreams map[string]*upstream
	log       *slog.Logger
}

func New(cfg *config.Config, logger *slog.Logger) *Server {
	s := &Server{cfg: cfg, upstreams: map[string]*upstream{}, log: logger}
	for name, p := range cfg.Providers {
		u := &upstream{name: name, cfg: p}
		u.rp = &httputil.ReverseProxy{
			Rewrite:       u.rewrite,
			FlushInterval: -1, // stream SSE chunks as they arrive
			ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
				logger.Error("upstream error", "provider", name, "err", err)
				writeError(w, http.StatusBadGateway, "api_error", fmt.Sprintf("claude-dispatch: provider %s: %v", name, err))
			},
		}
		s.upstreams[name] = u
	}
	return s
}

func (u *upstream) rewrite(pr *httputil.ProxyRequest) {
	pr.SetURL(u.cfg.Target)
	h := pr.Out.Header
	if u.cfg.Keyed() {
		// Never forward the client's Anthropic credentials to another provider.
		h.Del("Authorization")
		h.Del("X-Api-Key")
		key, _ := pr.In.Context().Value(ctxKey{}).(string)
		if u.cfg.Auth == config.AuthBearer {
			h.Set("Authorization", "Bearer "+key)
		} else {
			h.Set("X-Api-Key", key)
		}
	}
	stripBetas(h, u.cfg.StripBetas)
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/health" {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"status":"ok"}`)
		return
	}

	start := time.Now()
	var body []byte
	var model string
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v1/messages") {
		var err error
		body, err = io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			writeError(w, http.StatusRequestEntityTooLarge, "request_too_large", "claude-dispatch: "+err.Error())
			return
		}
		model = extractModel(body)
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	}

	u := s.route(model)
	log := s.log.With("method", r.Method, "path", r.URL.Path, "model", model, "provider", u.name)

	if u.cfg.Keyed() {
		key := strings.TrimSpace(os.Getenv(u.cfg.APIKeyEnv))
		if key == "" {
			msg := fmt.Sprintf("claude-dispatch: provider %s: $%s is not set in the proxy's environment", u.name, u.cfg.APIKeyEnv)
			log.Error("missing provider key", "env", u.cfg.APIKeyEnv)
			writeError(w, http.StatusBadRequest, "invalid_request_error", msg)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, key))
	}

	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	u.rp.ServeHTTP(rec, r)
	log.Info("request", "status", rec.status, "ms", time.Since(start).Milliseconds())
}

// route picks the first route whose glob matches the model (case-insensitive),
// else the default provider. Requests without a model (other endpoints) go to
// the default provider.
func (s *Server) route(model string) *upstream {
	if model != "" {
		m := strings.ToLower(model)
		for _, rt := range s.cfg.Routes {
			if ok, _ := path.Match(strings.ToLower(rt.Match), m); ok {
				return s.upstreams[rt.Provider]
			}
		}
	}
	return s.upstreams[s.cfg.DefaultProvider]
}

func extractModel(body []byte) string {
	var v struct {
		Model string `json:"model"`
	}
	_ = json.Unmarshal(body, &v)
	return v.Model
}

// stripBetas removes anthropic-beta values matching any glob in patterns.
func stripBetas(h http.Header, patterns []string) {
	if len(patterns) == 0 {
		return
	}
	var keep []string
	for _, line := range h.Values("Anthropic-Beta") {
		for _, b := range strings.Split(line, ",") {
			b = strings.TrimSpace(b)
			if b == "" || matchAny(patterns, b) {
				continue
			}
			keep = append(keep, b)
		}
	}
	h.Del("Anthropic-Beta")
	if len(keep) > 0 {
		h.Set("Anthropic-Beta", strings.Join(keep, ","))
	}
}

func matchAny(patterns []string, s string) bool {
	for _, p := range patterns {
		if ok, _ := path.Match(p, s); ok {
			return true
		}
	}
	return false
}

func writeError(w http.ResponseWriter, status int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":  "error",
		"error": map[string]string{"type": typ, "message": msg},
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController (used by ReverseProxy to flush SSE)
// reach the underlying writer.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
