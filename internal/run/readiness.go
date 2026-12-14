package run

import (
	"context"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

// readinessParams mirrors Rust's ReadinessConfig (run.rs:47-51).
type readinessParams struct {
	timeout  time.Duration
	interval time.Duration
}

// readinessConfig parses the readiness env overrides exactly like Rust's
// readiness_config (run.rs:53-68): parse as f64, keep only if > 0, else the
// default (60s / 0.5s).
func readinessConfig() readinessParams {
	return readinessParams{
		timeout:  envSeconds("SANDBOX_READINESS_TIMEOUT", 60*time.Second),
		interval: envSeconds("SANDBOX_READINESS_INTERVAL", 500*time.Millisecond),
	}
}

// envSeconds mirrors var().ok().and_then(parse).filter(>0).unwrap_or(default).
// The positive f>0 test (rather than f<=0 rejection) also drops NaN, matching
// Rust's filter(|v| *v > 0.0).
func envSeconds(key string, def time.Duration) time.Duration {
	v, ok := os.LookupEnv(key)
	if !ok {
		return def
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil || !(f > 0) {
		return def
	}
	return time.Duration(f * float64(time.Second))
}

// probeClient matches curl -fsS without -L: redirects are NOT followed (a 3xx
// still counts as success, ≥400 as failure).
var probeClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// httpReady GETs url like Rust's http_ready (curl -fsS): ready means the
// request completed with status < 400. The request is bounded by both ctx and
// the readiness deadline, so a hung server cannot outlive the timeout loop.
func httpReady(ctx context.Context, deadline time.Time, url string) bool {
	rctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	req, err := http.NewRequestWithContext(rctx, http.MethodGet, url, nil)
	if err != nil {
		return false
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode < 400
}
