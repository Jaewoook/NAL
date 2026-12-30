package metricsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/diskpurge"
	"github.com/jaewoook/server-monitor/internal/models"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func sampleMetrics() *models.SystemMetrics {
	return &models.SystemMetrics{
		Timestamp:          time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC),
		CPUPercent:         24.5,
		MemoryPercent:      50.0,
		MemoryUsedBytes:    64 * 1024 * 1024 * 1024,
		MemoryTotalBytes:   128 * 1024 * 1024 * 1024,
		DiskPercent:        60.0,
		DiskMountPoint:     "/",
		DiskUsedBytes:      600 * 1024 * 1024 * 1024,
		DiskTotalBytes:     1000 * 1024 * 1024 * 1024,
		DiskAvailableBytes: 400 * 1024 * 1024 * 1024,
		Disks: []models.DiskUsage{
			{
				MountPoint:     "/",
				Device:         "/dev/disk3s1s1",
				Fstype:         "apfs",
				TotalBytes:     1000 * 1024 * 1024 * 1024,
				UsedBytes:      600 * 1024 * 1024 * 1024,
				AvailableBytes: 400 * 1024 * 1024 * 1024,
				UsedPercent:    60.0,
			},
			{
				MountPoint:     "/Volumes/Data",
				Device:         "/dev/disk4s1",
				Fstype:         "apfs",
				TotalBytes:     2000 * 1024 * 1024 * 1024,
				UsedBytes:      500 * 1024 * 1024 * 1024,
				AvailableBytes: 1500 * 1024 * 1024 * 1024,
				UsedPercent:    25.0,
			},
		},
		CPUTempCelsius: 49.5,
		HasCPUTemp:     true,
		GPUTempCelsius: 42.0,
		HasGPUTemp:     true,
		GPUPercent:     18.2,
		HasGPUUtil:     true,
		UptimeSeconds:  7200,
		Load1:          1.1,
		Load5:          1.2,
		Load15:         1.3,
	}
}

func TestNewHandlerRequiresToken(t *testing.T) {
	if _, err := NewHandler("atlas", "   "); err == nil {
		t.Fatal("expected error for blank auth_token")
	}
}

func TestHandlerAuthAndResponses(t *testing.T) {
	const secret = "super-secret-metrics-token"
	var logBuf bytes.Buffer
	h, err := NewHandler("atlas", secret,
		WithCollector(func(context.Context) (*models.SystemMetrics, error) {
			return sampleMetrics(), nil
		}),
		WithLogger(log.New(&logBuf, "", 0)),
	)
	if err != nil {
		t.Fatalf("NewHandler failed: %v", err)
	}

	t.Run("missing auth returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
		if rec.Header().Get("WWW-Authenticate") == "" {
			t.Error("expected WWW-Authenticate header")
		}
	})

	t.Run("wrong token returns 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
		req.Header.Set("Authorization", "Bearer wrong-token")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})

	t.Run("wrong method returns 405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, MetricsPath, nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", rec.Code)
		}
		if rec.Header().Get("Allow") != http.MethodGet {
			t.Errorf("Allow = %q, want GET", rec.Header().Get("Allow"))
		}
	})

	t.Run("unknown path returns 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/other", nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("valid bearer returns metrics JSON", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
		req.Header.Set("Authorization", "Bearer "+secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("Content-Type = %q", ct)
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("Cache-Control = %q", cc)
		}
		var got Payload
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("invalid JSON: %v", err)
		}
		if got.Hostname != "atlas" || got.CPUPercent != 24.5 || got.GPUPercent != 18.2 {
			t.Errorf("unexpected payload: %+v", got)
		}
		if got.DiskPercent != 60.0 || got.DiskMountPoint != "/" || got.DiskTotalBytes != 1000*1024*1024*1024 ||
			got.DiskUsedBytes != 600*1024*1024*1024 || got.DiskAvailableBytes != 400*1024*1024*1024 {
			t.Errorf("unexpected primary disk payload fields: %+v", got)
		}
		if len(got.Disks) != 2 || got.Disks[0].MountPoint != "/" || got.Disks[1].MountPoint != "/Volumes/Data" {
			t.Errorf("unexpected disks list in payload: %+v", got.Disks)
		}
	})

	if strings.Contains(logBuf.String(), secret) {
		t.Errorf("auth token leaked into logs: %s", logBuf.String())
	}
}

func TestHandlerPartialAndNilMetrics(t *testing.T) {
	t.Run("partial metrics still returns 200", func(t *testing.T) {
		h, err := NewHandler("atlas", "tok",
			WithCollector(func(context.Context) (*models.SystemMetrics, error) {
				m := sampleMetrics()
				m.GPUFailed = true
				m.HasGPUUtil = false
				m.DiskFailed = true
				return m, errors.New("gpu probe failed")
			}),
		)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got Payload
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if !got.GPUFailed || !got.DiskFailed || got.CPUPercent != 24.5 {
			t.Errorf("unexpected partial payload: %+v", got)
		}
	})

	t.Run("nil metrics returns 503", func(t *testing.T) {
		h, err := NewHandler("atlas", "tok",
			WithCollector(func(context.Context) (*models.SystemMetrics, error) {
				return nil, errors.New("collector broken")
			}),
		)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
		req.Header.Set("Authorization", "Bearer tok")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("status = %d, want 503", rec.Code)
		}
	})
}

func TestFetchWithHandlerInMemory(t *testing.T) {
	const secret = "atlas-bearer-token-xyz"
	handler, err := NewHandler("atlas", secret, WithCollector(func(context.Context) (*models.SystemMetrics, error) {
		return sampleMetrics(), nil
	}))
	if err != nil {
		t.Fatal(err)
	}

	inMemClient := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Result(), nil
	}))

	t.Run("success", func(t *testing.T) {
		got, err := Fetch(context.Background(), inMemClient, "http://192.168.0.4:9109/metrics", secret)
		if err != nil {
			t.Fatalf("Fetch failed: %v", err)
		}
		if got.Hostname != "atlas" || got.MemoryPercent != 50.0 || !got.HasGPUUtil {
			t.Errorf("unexpected payload: %+v", got)
		}
	})

	t.Run("wrong token returns auth error without leaking token", func(t *testing.T) {
		_, err := Fetch(context.Background(), inMemClient, "http://192.168.0.4:9109/metrics", "bad-secret-value")
		if err == nil || !strings.Contains(err.Error(), "401") {
			t.Fatalf("expected HTTP 401 error, got %v", err)
		}
		if strings.Contains(err.Error(), "bad-secret-value") {
			t.Errorf("token leaked in error: %v", err)
		}
	})
}

func TestFetchValidationAndEdgeCases(t *testing.T) {
	t.Run("invalid URLs rejected", func(t *testing.T) {
		for _, bad := range []string{"", "ftp://192.168.0.4/metrics", "192.168.0.4:9109/metrics", "http://user:pass@192.168.0.4:9109/metrics"} {
			if _, err := Fetch(context.Background(), nil, bad, "tok"); err == nil {
				t.Errorf("expected error for URL %q", bad)
			}
		}
	})

	t.Run("missing auth token rejected", func(t *testing.T) {
		if _, err := Fetch(context.Background(), nil, "http://192.168.0.4:9109/metrics", "  "); err == nil {
			t.Error("expected error for blank auth token")
		}
	})

	t.Run("redirects are not followed", func(t *testing.T) {
		calls := 0
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			calls++
			h := make(http.Header)
			h.Set("Location", "http://evil.example/steal")
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     h,
				Body:       io.NopCloser(strings.NewReader("")),
				Request:    req,
			}, nil
		}))
		_, err := Fetch(context.Background(), client, "http://192.168.0.4:9109/metrics", "secret")
		if err == nil || !strings.Contains(err.Error(), "redirect") {
			t.Fatalf("expected redirect error, got %v", err)
		}
		if calls != 1 {
			t.Errorf("expected 1 call without following redirect, got %d", calls)
		}
	})

	t.Run("oversized body rejected", func(t *testing.T) {
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			big := strings.Repeat("a", MaxResponseBytes+10)
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(big)),
				Request:    req,
			}, nil
		}))
		_, err := Fetch(context.Background(), client, "http://192.168.0.4:9109/metrics", "secret")
		if err == nil || !strings.Contains(err.Error(), "too large") {
			t.Fatalf("expected too-large error, got %v", err)
		}
	})

	t.Run("invalid JSON rejected", func(t *testing.T) {
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("not-json")),
				Request:    req,
			}, nil
		}))
		_, err := Fetch(context.Background(), client, "http://192.168.0.4:9109/metrics", "secret")
		if err == nil || !strings.Contains(err.Error(), "invalid metrics JSON") {
			t.Fatalf("expected invalid JSON error, got %v", err)
		}
	})

	t.Run("timeout returns clean message", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}))
		_, err := Fetch(ctx, client, "http://192.168.0.4:9109/metrics", "secret")
		if err == nil || !strings.Contains(err.Error(), "timed out") {
			t.Fatalf("expected timeout error, got %v", err)
		}
	})

	t.Run("transport error redacts token", func(t *testing.T) {
		const secret = "top-secret-token"
		client := NewClient(5*time.Second, roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial failed with " + secret)
		}))
		_, err := Fetch(context.Background(), client, "http://192.168.0.4:9109/metrics", secret)
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("expected redacted error, got %v", err)
		}
	})
}

func TestRunRejectsInvalidConfig(t *testing.T) {
	cfg := config.DefaultConfig()
	if err := Run(context.Background(), cfg, nil); err == nil {
		t.Error("expected error when disabled")
	}

	cfg.MetricsAPI.Enabled = true
	cfg.MetricsAPI.AuthToken = "  "
	if err := Run(context.Background(), cfg, nil); err == nil {
		t.Error("expected error when auth_token is blank")
	}
}

func TestPurgeableMetricsJSON(t *testing.T) {
	m := sampleMetrics()
	m.DiskPurgeableBytes = new(uint64(104_613_846_474))
	m.Disks[0].PurgeableBytes = m.DiskPurgeableBytes
	m.Disks[1].PurgeableBytes = new(uint64)
	p := FromSystemMetrics("axis", m)
	*m.DiskPurgeableBytes = 999
	if p.DiskPurgeableBytes == nil || *p.DiskPurgeableBytes != 104_613_846_474 ||
		p.Disks[0].PurgeableBytes == nil || *p.Disks[0].PurgeableBytes != 104_613_846_474 {
		t.Fatalf("FromSystemMetrics aliased purgeable pointers: %+v", p)
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{`"disk_purgeable_bytes":104613846474`, `"purgeable_bytes":104613846474`, `"purgeable_bytes":0`} {
		if !bytes.Contains(data, []byte(field)) {
			t.Errorf("missing %s in %s", field, data)
		}
	}
	data, err = json.Marshal(FromSystemMetrics("atlas", sampleMetrics()))
	if err != nil || bytes.Contains(data, []byte("purgeable")) {
		t.Errorf("unavailable estimates must be omitted, got %s, %v", data, err)
	}
}

func TestFromSystemMetricsNilSafe(t *testing.T) {
	got := FromSystemMetrics("atlas", nil)
	if got.Hostname != "atlas" {
		t.Errorf("hostname = %q, want atlas", got.Hostname)
	}

	m := sampleMetrics()
	p := FromSystemMetrics("atlas", m)
	m.Disks[0].MountPoint = "/mutated"
	if p.Disks[0].MountPoint != "/" {
		t.Errorf("FromSystemMetrics aliased Disks slice: got %q, want '/'", p.Disks[0].MountPoint)
	}
}

func TestHandlerConcurrencyLimit(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	h, err := NewHandler("atlas", "tok",
		WithMaxConcurrent(1),
		WithCollector(func(context.Context) (*models.SystemMetrics, error) {
			close(entered)
			<-release
			return sampleMetrics(), nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	wg.Add(1)
	rec1 := httptest.NewRecorder()
	go func() {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
		req.Header.Set("Authorization", "Bearer tok")
		h.ServeHTTP(rec1, req)
	}()

	<-entered

	// Second concurrent authenticated scrape is rejected with 503.
	req2 := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
	req2.Header.Set("Authorization", "Bearer tok")
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusServiceUnavailable {
		t.Errorf("second concurrent status = %d, want 503", rec2.Code)
	}
	if rec2.Header().Get("Retry-After") == "" {
		t.Error("expected Retry-After header on 503")
	}

	// Unauthenticated request still gets 401 rather than 503.
	req3 := httptest.NewRequest(http.MethodGet, MetricsPath, nil)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusUnauthorized {
		t.Errorf("unauthenticated status = %d, want 401", rec3.Code)
	}

	close(release)
	wg.Wait()
	if rec1.Code != http.StatusOK {
		t.Errorf("first request status = %d, want 200", rec1.Code)
	}
}

func TestRunPreCanceledContextReturnsNilWithoutBinding(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.MetricsAPI.Enabled = true
	cfg.MetricsAPI.ListenAddr = "invalid-address-never-bound"
	cfg.MetricsAPI.AuthToken = "secret"

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := Run(ctx, cfg, nil); err != nil {
		t.Fatalf("expected nil on pre-canceled context, got %v", err)
	}
}

type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) { return 0, r.err }

type timeoutNetError struct{}

func (timeoutNetError) Error() string   { return "i/o timeout" }
func (timeoutNetError) Timeout() bool   { return true }
func (timeoutNetError) Temporary() bool { return true }

func TestFetchNormalizesNetAndBodyReadTimeouts(t *testing.T) {
	t.Run("net timeout error", func(t *testing.T) {
		client := NewClient(5*time.Second, roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, timeoutNetError{}
		}))
		_, err := Fetch(context.Background(), client, "http://192.168.0.4:9109/metrics", "secret")
		if err == nil || err.Error() != "metrics request timed out" {
			t.Fatalf("expected timeout error, got %v", err)
		}
	})

	t.Run("body read timeout", func(t *testing.T) {
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(errReader{err: context.DeadlineExceeded}),
				Request:    req,
			}, nil
		}))
		_, err := Fetch(context.Background(), client, "http://192.168.0.4:9109/metrics", "secret")
		if err == nil || err.Error() != "metrics request timed out" {
			t.Fatalf("expected timeout error on body read, got %v", err)
		}
	})
}

func TestPurgeURLFromMetricsURL(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "http://192.168.0.4:9109/metrics", want: "http://192.168.0.4:9109/purge"},
		{in: "http://192.168.0.4:9109/metrics/", want: "http://192.168.0.4:9109/purge"},
		{in: "https://atlas.local/sub/metrics?foo=1", want: "https://atlas.local/sub/purge"},
		{in: "http://192.168.0.4:9109/purge", want: "http://192.168.0.4:9109/purge"},
		{in: "http://192.168.0.4:9109", want: "http://192.168.0.4:9109/purge"},
		{in: "", wantErr: true},
		{in: "ftp://192.168.0.4/metrics", wantErr: true},
		{in: "http://user:pass@192.168.0.4:9109/metrics", wantErr: true},
	}
	for _, tc := range tests {
		got, err := PurgeURLFromMetricsURL(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("PurgeURLFromMetricsURL(%q) = %q, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("PurgeURLFromMetricsURL(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("PurgeURLFromMetricsURL(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestPurgeEndpointAndTriggerPurge(t *testing.T) {
	const secret = "atlas-purge-token"

	t.Run("auth and method checks", func(t *testing.T) {
		h, err := NewHandler("atlas", secret)
		if err != nil {
			t.Fatal(err)
		}

		reqGet := httptest.NewRequest(http.MethodGet, PurgePath, nil)
		reqGet.Header.Set("Authorization", "Bearer "+secret)
		recGet := httptest.NewRecorder()
		h.ServeHTTP(recGet, reqGet)
		if recGet.Code != http.StatusMethodNotAllowed || recGet.Header().Get("Allow") != http.MethodPost {
			t.Fatalf("GET /purge = %d (Allow=%q), want 405/POST", recGet.Code, recGet.Header().Get("Allow"))
		}

		reqUnauth := httptest.NewRequest(http.MethodPost, PurgePath, nil)
		recUnauth := httptest.NewRecorder()
		h.ServeHTTP(recUnauth, reqUnauth)
		if recUnauth.Code != http.StatusUnauthorized {
			t.Fatalf("unauth POST /purge = %d, want 401", recUnauth.Code)
		}
	})

	t.Run("not configured returns 501 with structured result", func(t *testing.T) {
		h, err := NewHandler("atlas", secret)
		if err != nil {
			t.Fatal(err)
		}
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Result(), nil
		}))
		res, err := TriggerPurge(context.Background(), client, "http://192.168.0.4:9109/metrics", secret)
		if err != nil {
			t.Fatalf("TriggerPurge failed: %v", err)
		}
		if res.Status != diskpurge.StatusNotConfigured || res.Hostname != "atlas" {
			t.Errorf("unexpected result: %+v", res)
		}
	})

	t.Run("enabled runner executes purge and enforces cooldown", func(t *testing.T) {
		cfg := config.DefaultConfig()
		cfg.Server.Name = "atlas"
		cfg.Health.Disk.Purge = config.DiskPurgeConfig{
			Enabled:         true,
			Command:         []string{"/usr/bin/true"},
			TimeoutSeconds:  30,
			CooldownMinutes: 5,
		}
		now := time.Date(2026, 12, 30, 2, 0, 0, 0, time.UTC)
		const gib = uint64(1024 * 1024 * 1024)
		calls := 0
		runner := diskpurge.NewRunner(cfg,
			diskpurge.WithClock(func() time.Time { return now }),
			diskpurge.WithDiskUsage(func(context.Context, string) (*diskpurge.DiskSnapshot, error) {
				calls++
				if calls == 1 {
					return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 200 * gib, UsedBytes: 180 * gib, AvailableBytes: 20 * gib, UsedPercent: 90}, nil
				}
				return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 200 * gib, UsedBytes: 150 * gib, AvailableBytes: 50 * gib, UsedPercent: 75}, nil
			}),
			diskpurge.WithCommandExec(func(context.Context, []string) (string, int, error) {
				return "purged", 0, nil
			}),
		)

		h, err := NewHandler("atlas", secret, WithPurgeRunner(runner))
		if err != nil {
			t.Fatal(err)
		}
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodPost || req.URL.Path != PurgePath {
				t.Errorf("unexpected request: %s %s", req.Method, req.URL.Path)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Result(), nil
		}))

		res1, err := TriggerPurge(context.Background(), client, "http://192.168.0.4:9109/metrics", secret)
		if err != nil {
			t.Fatalf("first TriggerPurge failed: %v", err)
		}
		if res1.Status != diskpurge.StatusOK || res1.FreedBytes != int64(30*gib) {
			t.Fatalf("unexpected first result: %+v", res1)
		}

		// Immediate second call hits cooldown (HTTP 429) and still returns structured Result.
		res2, err := TriggerPurge(context.Background(), client, "http://192.168.0.4:9109/metrics", secret)
		if err != nil {
			t.Fatalf("second TriggerPurge failed: %v", err)
		}
		if res2.Status != diskpurge.StatusCooldown || res2.CooldownRemainingSecs <= 0 {
			t.Fatalf("expected cooldown result, got %+v", res2)
		}
	})

	t.Run("older peer returning 404 gives clear message", func(t *testing.T) {
		client := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNotFound,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("404 page not found")),
				Request:    req,
			}, nil
		}))
		_, err := TriggerPurge(context.Background(), client, "http://192.168.0.4:9109/metrics", secret)
		if err == nil || !strings.Contains(err.Error(), "not supported") {
			t.Fatalf("expected unsupported error, got %v", err)
		}
	})

	t.Run("wrong token redacted on error", func(t *testing.T) {
		client := NewClient(5*time.Second, roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("dial failed with top-secret-purge-token")
		}))
		_, err := TriggerPurge(context.Background(), client, "http://192.168.0.4:9109/metrics", "top-secret-purge-token")
		if err == nil || strings.Contains(err.Error(), "top-secret-purge-token") {
			t.Fatalf("token leaked in error: %v", err)
		}
	})

	t.Run("non-JSON 500 and empty-status 200 return clean errors", func(t *testing.T) {
		client500 := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusInternalServerError,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader("internal error")),
				Request:    req,
			}, nil
		}))
		if _, err := TriggerPurge(context.Background(), client500, "http://192.168.0.4:9109/metrics", secret); err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("expected HTTP 500 error, got %v", err)
		}

		clientEmpty200 := NewClient(5*time.Second, roundTripFunc(func(req *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(`{}`)),
				Request:    req,
			}, nil
		}))
		if _, err := TriggerPurge(context.Background(), clientEmpty200, "http://192.168.0.4:9109/metrics", secret); err == nil || !strings.Contains(err.Error(), "invalid purge JSON") {
			t.Errorf("expected invalid purge JSON error, got %v", err)
		}
	})
}

func TestPurgeEndpointExtendsWriteDeadlinePastServerWriteTimeout(t *testing.T) {
	const secret = "deadline-test-token"
	cfg := config.DefaultConfig()
	cfg.Server.Name = "atlas"
	cfg.Health.Disk.Purge = config.DiskPurgeConfig{
		Enabled:         true,
		Command:         []string{"/usr/bin/true"},
		TimeoutSeconds:  5,
		CooldownMinutes: 0,
	}
	runner := diskpurge.NewRunner(cfg,
		diskpurge.WithDiskUsage(func(context.Context, string) (*diskpurge.DiskSnapshot, error) {
			return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		diskpurge.WithCommandExec(func(context.Context, []string) (string, int, error) {
			time.Sleep(150 * time.Millisecond)
			return "slow-ok", 0, nil
		}),
	)

	h, err := NewHandler("atlas", secret, WithPurgeRunner(runner))
	if err != nil {
		t.Fatal(err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()

	// Intentionally set WriteTimeout (50ms) shorter than the 150ms purge command
	// to prove ResponseController.SetWriteDeadline extends it for POST /purge.
	srv := &http.Server{
		Handler:      h,
		WriteTimeout: 50 * time.Millisecond,
	}
	go func() { _ = srv.Serve(ln) }()
	defer func() { _ = srv.Close() }()

	client := NewClient(5*time.Second, nil)
	res, err := TriggerPurge(context.Background(), client, "http://"+ln.Addr().String()+"/metrics", secret)
	if err != nil {
		t.Fatalf("TriggerPurge failed despite ResponseController deadline extension: %v", err)
	}
	if res.Status != diskpurge.StatusOK || res.Output != "slow-ok" {
		t.Fatalf("unexpected result: %+v", res)
	}
}

func TestRunShutdownCancelsInFlightPurge(t *testing.T) {
	const secret = "shutdown-purge-token"
	cfg := config.DefaultConfig()
	cfg.Server.Name = "atlas"
	cfg.MetricsAPI.Enabled = true
	cfg.MetricsAPI.AuthToken = secret
	cfg.Health.Disk.Purge = config.DiskPurgeConfig{
		Enabled:         true,
		Command:         []string{"/usr/bin/true"},
		TimeoutSeconds:  30,
		CooldownMinutes: 0,
	}

	// Pick a free port then release it for Run.
	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := probe.Addr().String()
	_ = probe.Close()
	cfg.MetricsAPI.ListenAddr = addr

	entered := make(chan struct{})
	canceled := make(chan struct{})
	runner := diskpurge.NewRunner(cfg,
		diskpurge.WithDiskUsage(func(context.Context, string) (*diskpurge.DiskSnapshot, error) {
			return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 100, UsedBytes: 50, AvailableBytes: 50, UsedPercent: 50}, nil
		}),
		diskpurge.WithCommandExec(func(ctx context.Context, _ []string) (string, int, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return "", -1, ctx.Err()
		}),
	)

	runCtx, cancelRun := context.WithCancel(context.Background())
	runDone := make(chan error, 1)
	go func() {
		runDone <- Run(runCtx, cfg, log.New(io.Discard, "", 0), WithPurgeRunner(runner))
	}()

	// Wait briefly for server to listen, then issue POST /purge.
	client := NewClient(5*time.Second, nil)
	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		for i := 0; i < 20; i++ {
			_, err := TriggerPurge(context.Background(), client, "http://"+addr+"/metrics", secret)
			if err == nil || !strings.Contains(err.Error(), "connection refused") {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
	}()

	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		cancelRun()
		t.Fatal("in-flight purge never started")
	}

	// Cancel daemon context; BaseContext must propagate cancellation to the purge immediately.
	cancelRun()

	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("daemon shutdown did not cancel in-flight purge request")
	}

	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("Run returned error on clean shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not exit cleanly after canceling in-flight purge")
	}
	<-reqDone
}

func TestRunLogsPurgeWarningWhenEnabledWithoutCommand(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "atlas"
	cfg.MetricsAPI.Enabled = true
	cfg.MetricsAPI.ListenAddr = "127.0.0.1:0"
	cfg.MetricsAPI.AuthToken = "test-startup-token"
	cfg.Health.Disk.Purge.Enabled = true
	cfg.Health.Disk.Purge.Command = nil

	var logBuf bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	if err := Run(ctx, cfg, log.New(&logBuf, "", 0)); err != nil {
		t.Fatalf("Run failed: %v", err)
	}
	logs := logBuf.String()
	if strings.Contains(logs, "serving authenticated /metrics and /purge") {
		t.Errorf("should not advertise active /purge when command is empty:\n%s", logs)
	}
	if !strings.Contains(logs, "warning: health.disk.purge.enabled is true but no purge command is configured") {
		t.Errorf("expected startup warning for empty purge command:\n%s", logs)
	}
	if strings.Contains(logs, "test-startup-token") {
		t.Errorf("auth token leaked into startup logs:\n%s", logs)
	}
}
