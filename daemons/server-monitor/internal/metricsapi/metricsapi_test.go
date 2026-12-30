package metricsapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jaewoook/server-monitor/internal/config"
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
