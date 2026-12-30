package slackcommands

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/socketmode"

	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/diskpurge"
	"github.com/jaewoook/server-monitor/internal/metricsapi"
	"github.com/jaewoook/server-monitor/internal/models"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func testConfig() *config.Config {
	cfg := config.DefaultConfig()
	cfg.Server.Name = "axis"
	cfg.Notifications.Commands = config.SlackSocketConfig{
		Enabled:      true,
		AppToken:     "xapp-test",
		BotToken:     "xoxb-test",
		TeamID:       "T123",
		AllowedUsers: []string{"U111"},
		AllowedChans: []string{"C222"},
		Command:      config.SlackSocketCommandConfig{Name: "/server-monitor"},
		Peers: []config.SlackSocketPeerConfig{{
			Name:      "atlas",
			URL:       "http://192.168.0.4:9109/metrics",
			AuthToken: "atlas-test-token",
		}},
		PeerTimeoutSec: 5,
	}
	return cfg
}

func healthyMetrics(host string) *metricsapi.Payload {
	return &metricsapi.Payload{
		Hostname:           host,
		Timestamp:          time.Now().Format(time.RFC3339),
		CPUPercent:         12.5,
		MemoryPercent:      62.5,
		MemoryUsedBytes:    10 * 1024 * 1024 * 1024,
		MemoryTotalBytes:   16 * 1024 * 1024 * 1024,
		DiskPercent:        50.0,
		DiskMountPoint:     "/",
		DiskUsedBytes:      250 * 1024 * 1024 * 1024,
		DiskTotalBytes:     500 * 1024 * 1024 * 1024,
		DiskAvailableBytes: 250 * 1024 * 1024 * 1024,
		Disks: []metricsapi.DiskPayload{
			{
				MountPoint:     "/",
				Fstype:         "apfs",
				TotalBytes:     500 * 1024 * 1024 * 1024,
				UsedBytes:      250 * 1024 * 1024 * 1024,
				AvailableBytes: 250 * 1024 * 1024 * 1024,
				UsedPercent:    50.0,
			},
		},
		CPUTempCelsius: 55.0,
		HasCPUTemp:     true,
		GPUTempCelsius: 48.0,
		HasGPUTemp:     true,
		GPUPercent:     33.3,
		HasGPUUtil:     true,
		UptimeSeconds:  3600,
	}
}

type reply struct {
	channelID string
	userID    string
	text      string
}

func TestParseSubcommand(t *testing.T) {
	tests := []struct {
		text       string
		wantKind   string
		wantFilter string
		wantErr    bool
	}{
		{text: "ram", wantKind: "ram"},
		{text: "disk", wantKind: "disk"},
		{text: "disk atlas", wantKind: "disk", wantFilter: "atlas"},
		{text: "usage", wantKind: "usage"},
		{text: "temperature atlas", wantKind: "temperature", wantFilter: "atlas"},
		{text: "purge", wantKind: "purge"},
		{text: "purge axis", wantKind: "purge", wantFilter: "axis"},
		{text: "PURGE atlas", wantKind: "purge", wantFilter: "atlas"},
		{text: "  RAM   Axis ", wantKind: "ram", wantFilter: "axis"},
		{text: "", wantErr: true},
		{text: "network", wantErr: true},
		{text: "help", wantErr: true},
		{text: "ram axis atlas", wantErr: true},
		{text: "; rm -rf /", wantErr: true},
		{text: "ram $(whoami)", wantErr: true},
		{text: "ram --host=evil.example.com", wantErr: true},
	}
	for _, tc := range tests {
		kind, filter, err := parseSubcommand(tc.text)
		if tc.wantErr {
			if err == nil {
				t.Errorf("parseSubcommand(%q): expected error, got kind=%q filter=%q", tc.text, kind, filter)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseSubcommand(%q): unexpected error %v", tc.text, err)
			continue
		}
		if kind != tc.wantKind || filter != tc.wantFilter {
			t.Errorf("parseSubcommand(%q) = (%q, %q), want (%q, %q)", tc.text, kind, filter, tc.wantKind, tc.wantFilter)
		}
	}
}

func TestHandleUnauthorizedScopes(t *testing.T) {
	cfg := testConfig()
	called := false
	h := NewHandler(cfg,
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			called = true
			return healthyMetrics("axis"), nil
		}),
	)

	invocations := map[string]Invocation{
		"wrong workspace": {TeamID: "T999", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "ram"},
		"wrong user":      {TeamID: "T123", ChannelID: "C222", UserID: "U999", Command: "/server-monitor", Text: "ram"},
		"wrong channel":   {TeamID: "T123", ChannelID: "C999", UserID: "U111", Command: "/server-monitor", Text: "ram"},
	}
	for name, inv := range invocations {
		called = false
		var replies []reply
		h.Handle(context.Background(), inv, func(_ context.Context, ch, u, text string) error {
			replies = append(replies, reply{ch, u, text})
			return nil
		})
		if called {
			t.Errorf("%s: metrics collected for unauthorized invocation", name)
		}
		if len(replies) != 0 {
			t.Errorf("%s: replied %q to unauthorized invocation", name, replies[0].text)
		}
	}
}

func TestHandleEmptyAllowListsAllowWorkspaceMembers(t *testing.T) {
	cfg := testConfig()
	cfg.Notifications.Commands.AllowedUsers = nil
	cfg.Notifications.Commands.AllowedChans = nil
	cfg.Notifications.Commands.TeamID = ""
	h := NewHandler(cfg,
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return healthyMetrics("axis"), nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			return healthyMetrics("atlas"), nil
		}),
	)
	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "TANY", ChannelID: "CANY", UserID: "UANY", Command: "/server-monitor", Text: "ram"},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	if !strings.Contains(got, "RAM") {
		t.Errorf("expected RAM reply for workspace member, got: %q", got)
	}
}

func TestHandleUsageErrors(t *testing.T) {
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return healthyMetrics("axis"), nil
		}),
	)
	for _, text := range []string{"", "network", "bogus", "ram axis atlas"} {
		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: text},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		if !strings.Contains(got, "Usage:") {
			t.Errorf("text %q: expected usage reply, got %q", text, got)
		}
	}
}

func TestHandleUnknownHostFilter(t *testing.T) {
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return healthyMetrics("axis"), nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			t.Error("peer fetched for unknown host filter")
			return nil, nil
		}),
	)
	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "usage evil.example.com"},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	if !strings.Contains(got, "unknown host") {
		t.Errorf("expected unknown-host error, got %q", got)
	}
}

func TestHandleBothHostsDefault(t *testing.T) {
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return healthyMetrics("axis"), nil
		}),
		WithPeerFetcher(func(_ context.Context, peer config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			if peer.URL != "http://192.168.0.4:9109/metrics" || peer.AuthToken != "atlas-test-token" {
				return nil, fmt.Errorf("unexpected peer config %+v", peer)
			}
			m := healthyMetrics("atlas")
			return m, nil
		}),
	)
	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "usage"},
		func(_ context.Context, ch, u, text string) error {
			if ch != "C222" || u != "U111" {
				t.Errorf("reply not private to invoker: channel=%q user=%q", ch, u)
			}
			got = text
			return nil
		})
	for _, want := range []string{"axis", "atlas", "CPU:", "RAM:", "Disk (/): 50.0% (250.0 GiB / 500.0 GiB, 250.0 GiB free)", "GPU:", "33.3%"} {
		if !strings.Contains(got, want) {
			t.Errorf("usage reply missing %q:\n%s", want, got)
		}
	}
}

func TestHandleDefaultHTTPPeerFetcherEndToEnd(t *testing.T) {
	cfg := testConfig()
	peerHandler, err := metricsapi.NewHandler("atlas", "atlas-test-token",
		metricsapi.WithCollector(func(context.Context) (*models.SystemMetrics, error) {
			return &models.SystemMetrics{
				Timestamp:          time.Now(),
				CPUPercent:         21.0,
				MemoryPercent:      44.0,
				MemoryUsedBytes:    56 * 1024 * 1024 * 1024,
				MemoryTotalBytes:   128 * 1024 * 1024 * 1024,
				DiskPercent:        35.0,
				DiskMountPoint:     "/",
				DiskUsedBytes:      350 * 1024 * 1024 * 1024,
				DiskTotalBytes:     1000 * 1024 * 1024 * 1024,
				DiskAvailableBytes: 650 * 1024 * 1024 * 1024,
				Disks: []models.DiskUsage{
					{
						MountPoint:     "/",
						Fstype:         "apfs",
						TotalBytes:     1000 * 1024 * 1024 * 1024,
						UsedBytes:      350 * 1024 * 1024 * 1024,
						AvailableBytes: 650 * 1024 * 1024 * 1024,
						UsedPercent:    35.0,
					},
				},
				CPUTempCelsius: 51.0,
				HasCPUTemp:     true,
				GPUTempCelsius: 46.0,
				HasGPUTemp:     true,
				GPUPercent:     19.5,
				HasGPUUtil:     true,
				UptimeSeconds:  5400,
			}, nil
		}),
	)
	if err != nil {
		t.Fatal(err)
	}

	h := NewHandler(cfg,
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return healthyMetrics("axis"), nil
		}),
		WithHTTPTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			peerHandler.ServeHTTP(rec, req)
			return rec.Result(), nil
		})),
	)

	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "usage atlas"},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	for _, want := range []string{"*atlas*", "CPU: 21.0%", "RAM: 44.0% (56.0 GiB / 128.0 GiB)", "Disk (/): 35.0% (350.0 GiB / 1000.0 GiB, 650.0 GiB free)", "GPU: 19.5%"} {
		if !strings.Contains(got, want) {
			t.Errorf("HTTP peer reply missing %q:\n%s", want, got)
		}
	}
}

func TestHandleHostFilter(t *testing.T) {
	localCalls, peerCalls := 0, 0
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			localCalls++
			return healthyMetrics("axis"), nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			peerCalls++
			return healthyMetrics("atlas"), nil
		}),
	)
	run := func(text string) string {
		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: text},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		return got
	}

	got := run("ram atlas")
	if !strings.Contains(got, "atlas") || strings.Contains(got, "axis") {
		t.Errorf("expected atlas-only reply, got:\n%s", got)
	}
	if localCalls != 0 || peerCalls != 1 {
		t.Errorf("local=%d peer=%d, want 0/1", localCalls, peerCalls)
	}

	got = run("temperature axis")
	if !strings.Contains(got, "axis") || strings.Contains(got, "atlas") {
		t.Errorf("expected axis-only reply, got:\n%s", got)
	}
	if localCalls != 1 || peerCalls != 1 {
		t.Errorf("local=%d peer=%d, want 1/1", localCalls, peerCalls)
	}
}

func TestHandlePartialHostFailure(t *testing.T) {
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return healthyMetrics("axis"), nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			return nil, errors.New("metrics request timed out")
		}),
	)
	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "ram"},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	if !strings.Contains(got, "axis") || !strings.Contains(got, "62.5%") {
		t.Errorf("healthy host section missing:\n%s", got)
	}
	if !strings.Contains(got, "atlas") || !strings.Contains(got, "Error:") || !strings.Contains(got, "metrics request timed out") {
		t.Errorf("failed host error section missing:\n%s", got)
	}
}

func TestHandleMissingGPUData(t *testing.T) {
	m := healthyMetrics("axis")
	m.HasGPUUtil = false
	m.GPUPercent = 0
	m.HasGPUTemp = false
	m.GPUTempCelsius = 0
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return m, nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			return healthyMetrics("atlas"), nil
		}),
	)

	var usage, temp string
	for i := 0; i < 2; i++ {
		text := "usage"
		if i == 1 {
			text = "temperature"
		}
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: text},
			func(_ context.Context, _, _, replyText string) error {
				if i == 0 {
					usage = replyText
				} else {
					temp = replyText
				}
				return nil
			})
	}
	if !strings.Contains(usage, "GPU: _unavailable_") {
		t.Errorf("usage reply must mark GPU unavailable, not 0%%:\n%s", usage)
	}
	if strings.Contains(usage, "GPU: 0.0%") {
		t.Errorf("usage reply fabricated 0%% GPU:\n%s", usage)
	}
	if !strings.Contains(temp, "GPU temp: _unavailable_") {
		t.Errorf("temperature reply must mark GPU unavailable:\n%s", temp)
	}
	if !strings.Contains(temp, "CPU temp: 55.0°C") {
		t.Errorf("CPU temperature missing:\n%s", temp)
	}
}

func TestHandleGPUFailedReportsError(t *testing.T) {
	m := healthyMetrics("axis")
	m.HasGPUUtil = false
	m.GPUFailed = true
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return m, nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			return healthyMetrics("atlas"), nil
		}),
	)
	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "usage"},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	if !strings.Contains(got, "GPU: error") {
		t.Errorf("expected explicit GPU error, got:\n%s", got)
	}
}

func TestRAMCapacityFormatting(t *testing.T) {
	h := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return healthyMetrics("axis"), nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			return healthyMetrics("atlas"), nil
		}),
	)
	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "ram"},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	if !strings.Contains(got, "62.5% (10.0 GiB / 16.0 GiB)") {
		t.Errorf("RAM line missing capacity:\n%s", got)
	}

	// Capacity unknown: percentage alone, no fabricated zeros.
	m := healthyMetrics("axis")
	m.MemoryUsedBytes = 0
	m.MemoryTotalBytes = 0
	h2 := NewHandler(testConfig(),
		WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
			return m, nil
		}),
		WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
			return healthyMetrics("atlas"), nil
		}),
	)
	h2.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "ram"},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	if !strings.Contains(got, "RAM: 62.5%\n") {
		t.Errorf("expected bare percentage without capacity:\n%s", got)
	}
}

func TestPostJSON(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var body map[string]string
		var contentType string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			contentType = r.Header.Get("Content-Type")
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("bad body: %v", err)
			}
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		err := postJSON(context.Background(), srv.Client(), srv.URL, map[string]string{"response_type": "ephemeral", "text": "hi"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if body["response_type"] != "ephemeral" {
			t.Errorf("payload = %v", body)
		}
		if contentType != "application/json" {
			t.Errorf("content-type = %q", contentType)
		}
	})

	t.Run("server error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()
		err := postJSON(context.Background(), srv.Client(), srv.URL, map[string]string{})
		if err == nil || !strings.Contains(err.Error(), "500") {
			t.Errorf("expected status-500 error, got %v", err)
		}
		// Error text must not contain the (credential-bearing) URL.
		if strings.Contains(err.Error(), srv.URL) {
			t.Errorf("error leaked response URL: %v", err)
		}
	})

	t.Run("transport error hides the webhook", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		srv.Close()
		url := srv.URL + "/fixture-webhook"
		err := postJSON(context.Background(), srv.Client(), url, map[string]string{})
		if err == nil || strings.Contains(err.Error(), "fixture-webhook") || strings.Contains(err.Error(), srv.URL) {
			t.Fatalf("expected a transport failure with the URL hidden, got %v", err)
		}
	})
}

func TestStripTokenFromError(t *testing.T) {
	in := errors.New(`invalid_auth token xoxb-123456-abcdef`)
	out := stripTokenFromError(in)
	if strings.Contains(out.Error(), "xoxb-123456") {
		t.Errorf("token not redacted: %v", out)
	}
	if !strings.Contains(out.Error(), "[redacted]") {
		t.Errorf("expected redaction marker: %v", out)
	}
	if stripTokenFromError(nil) != nil {
		t.Error("nil must stay nil")
	}
}

// fakeListener records slash-command registrations and replays one canned
// invocation through the real socketmode dispatcher, exercising the Run glue
// without a WebSocket connection.
type fakeListener struct {
	mu       sync.Mutex
	command  string
	handler  socketmode.SocketmodeHandlerFunc
	defaultF socketmode.SocketmodeHandlerFunc
	runErr   error
}

func (f *fakeListener) RunEventLoopContext(ctx context.Context) error {
	f.mu.Lock()
	handler, command := f.handler, f.command
	f.mu.Unlock()

	if handler != nil && command != "" {
		api := slack.New("xoxb-fake-token", slack.OptionLog(discardLogger{}))
		client := socketmode.New(api, socketmode.OptionLog(log.New(io.Discard, "fake: ", 0)))
		handler(&socketmode.Event{
			Type: socketmode.EventTypeSlashCommand,
			Data: slack.SlashCommand{
				TeamID:      "T-UNAUTHORIZED",
				ChannelID:   "C222",
				UserID:      "U111",
				Command:     command,
				Text:        "ram",
				ResponseURL: "",
			},
			Request: &socketmode.Request{Type: "slash_commands", EnvelopeID: "env-1"},
		}, client)
	}

	// Wait for cancellation like the real event loop.
	<-ctx.Done()
	return f.runErr
}

func (f *fakeListener) HandleSlashCommand(command string, fn socketmode.SocketmodeHandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.command, f.handler = command, fn
}

func (f *fakeListener) HandleDefault(fn socketmode.SocketmodeHandlerFunc) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.defaultF = fn
}

func TestRunDispatchesCommandAndAcks(t *testing.T) {
	fake := &fakeListener{}
	origNew, origAck := newListener, socketmodeAck
	defer func() { newListener, socketmodeAck = origNew, origAck }()

	newListener = func(*config.Config) listener { return fake }

	var acked []string
	socketmodeAck = func(_ context.Context, _ *socketmode.Client, envelopeID string) error {
		acked = append(acked, envelopeID)
		return nil
	}

	// Intercept the handler's reply path by overriding the metrics source via
	// config-driven handler: Run builds its own handler, so assert on the
	// ack and clean shutdown instead of Slack delivery.
	cfg := testConfig()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, log.New(io.Discard, "", 0)) }()

	select {
	case err := <-done:
		t.Fatalf("Run returned before cancellation: %v", err)
	case <-time.After(150 * time.Millisecond):
	}
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run error after cancellation: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}

	if len(acked) != 1 || acked[0] != "env-1" {
		t.Errorf("expected one ack for env-1, got %v", acked)
	}
}

func TestSocketModeUsesAppLevelToken(t *testing.T) {
	cfg := testConfig().Notifications.Commands
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/apps.connections.open" || r.Header.Get("Authorization") != "Bearer "+cfg.AppToken {
			t.Error("Socket Mode connection request did not use the app-level token")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true,"url":"wss://example.test/socket"}`)
	}))
	defer srv.Close()

	client := socketmode.New(newSlackAPI(cfg, slack.OptionAPIURL(srv.URL+"/"), slack.OptionHTTPClient(srv.Client())))
	if _, _, err := client.OpenContext(context.Background()); err != nil {
		t.Fatalf("failed to open test connection: %v", err)
	}
}

func TestProductionAxisNameAcceptsShortHostFilter(t *testing.T) {
	cfg := testConfig()
	cfg.Server.Name = "NAL-Axis"
	handler := NewHandler(cfg)
	local, peers := handler.targets("axis")
	if !local || len(peers) != 0 {
		t.Fatal("the short Axis name should target only the local host")
	}
}

func TestRunRejectsInvalidConfig(t *testing.T) {
	cfg := testConfig()
	cfg.Notifications.Commands.Enabled = false
	if err := Run(context.Background(), cfg, nil); err == nil {
		t.Error("expected error when disabled")
	}

	cfg = testConfig()
	cfg.Notifications.Commands.AppToken = "  "
	if err := Run(context.Background(), cfg, nil); err == nil {
		t.Error("expected error with blank app token")
	}
	cfg = testConfig()
	cfg.Notifications.Commands.BotToken = ""
	if err := Run(context.Background(), cfg, nil); err == nil {
		t.Error("expected error with blank bot token")
	}
	cfg = testConfig()
	cfg.Notifications.Commands.TeamID = ""
	if err := Run(context.Background(), cfg, nil); err == nil {
		t.Error("expected error with no Slack workspace")
	}
}

func TestRunBacksOffAfterFatalError(t *testing.T) {
	fake := &fakeListener{runErr: errors.New("dial failed")}
	origNew, origAck := newListener, socketmodeAck
	defer func() { newListener, socketmodeAck = origNew, origAck }()

	var mu sync.Mutex
	calls := 0
	newListener = func(*config.Config) listener {
		mu.Lock()
		calls++
		mu.Unlock()
		return fake
	}
	socketmodeAck = func(context.Context, *socketmode.Client, string) error { return nil }

	cfg := testConfig()
	cfg.Notifications.Commands.AllowedUsers = nil
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg, log.New(io.Discard, "", 0)) }()

	// Give the first attempt time to fail, then cancel during backoff.
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("expected nil after cancellation, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Run did not return during backoff cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Errorf("listener constructed %d times, want 1 (no hot-loop)", calls)
	}
}

func TestStripTokenFromErrorVariants(t *testing.T) {
	got := stripTokenFromError(errors.New(`failed with xoxe.xoxb-SECRET" in body`))
	if strings.Contains(got.Error(), "SECRET") {
		t.Errorf("xox token leaked: %v", got)
	}
	gotApp := stripTokenFromError(errors.New(`invalid_auth xapp-1-A123-SECRET-TOKEN`))
	if strings.Contains(gotApp.Error(), "SECRET-TOKEN") {
		t.Errorf("xapp token leaked: %v", gotApp)
	}
}

func TestFormatHostSectionNilMetricsWithoutErrorDoesNotPanic(t *testing.T) {
	got := formatHostSection("ram", hostResult{DisplayName: "atlas"})
	if !strings.Contains(got, "Error: metrics unavailable") {
		t.Errorf("expected explicit error for nil metrics, got:\n%s", got)
	}
}

func TestHandlerUsageUsesConfiguredCommandName(t *testing.T) {
	cfg := testConfig()
	cfg.Notifications.Commands.Command.Name = "/nal-status"
	h := NewHandler(cfg)
	var got string
	h.Handle(context.Background(),
		Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/nal-status", Text: ""},
		func(_ context.Context, _, _, text string) error {
			got = text
			return nil
		})
	if !strings.Contains(got, "/nal-status") {
		t.Errorf("expected configured command name in usage reply, got: %q", got)
	}
}

func TestSlackPurgeableCapacity(t *testing.T) {
	newPayload := func(t *testing.T) metricsapi.Payload {
		t.Helper()
		var payload metricsapi.Payload
		if err := json.Unmarshal([]byte(`{
			"disk_mount_point":"/","disk_percent":90,"disk_total_bytes":107374182400,
			"disk_used_bytes":96636764160,"disk_available_bytes":10737418240,
			"disk_purgeable_bytes":21474836480,
			"disks":[
				{"mount_point":"/","used_percent":90,"total_bytes":107374182400,
				 "used_bytes":96636764160,"available_bytes":10737418240,"purgeable_bytes":21474836480},
				{"mount_point":"/Volumes/Other","total_bytes":1073741824,"purgeable_bytes":0}
			]}`), &payload); err != nil {
			t.Fatal(err)
		}
		return payload
	}

	t.Run("disk includes purgeable estimates", func(t *testing.T) {
		payload := newPayload(t)
		host := hostResult{DisplayName: "axis", Metrics: &payload}
		reply := formatHostSection("disk", host)
		if !strings.Contains(reply, "90.0% (90.0 GiB / 100.0 GiB, 10.0 GiB free)") ||
			strings.Count(reply, "Purgeable (estimated): 20.0 GiB") != 1 ||
			!strings.Contains(reply, "Purgeable (estimated): 0 B") {
			t.Fatalf("expected separate free space and per-mount estimates:\n%s", reply)
		}
		payload.Disks = nil
		if got := formatHostSection("disk", host); !strings.Contains(got, "Purgeable (estimated): 20.0 GiB") {
			t.Errorf("missing primary-only estimate:\n%s", got)
		}
		payload.DiskFailed = true
		if got := formatHostSection("disk", host); strings.Contains(got, "Purgeable") {
			t.Errorf("failed disk showed an estimate:\n%s", got)
		}
		host.Metrics = healthyMetrics("atlas")
		if got := formatHostSection("disk", host); strings.Contains(got, "Purgeable") {
			t.Errorf("legacy peer showed a fabricated estimate:\n%s", got)
		}
	})

	t.Run("usage omits purgeable estimates", func(t *testing.T) {
		payload := newPayload(t)
		host := hostResult{DisplayName: "axis", Metrics: &payload}
		if got := formatHostSection("usage", host); strings.Contains(got, "Purgeable") {
			t.Errorf("usage reply must omit purgeable estimates:\n%s", got)
		}
		payload.Disks = nil
		if got := formatHostSection("usage", host); strings.Contains(got, "Purgeable") {
			t.Errorf("primary-only usage reply must omit purgeable estimates:\n%s", got)
		}
	})
}

func TestHandleDiskSubcommandAndEdgeCases(t *testing.T) {
	t.Run("multi-mount disk reply", func(t *testing.T) {
		axisMetrics := healthyMetrics("axis")
		axisMetrics.Disks = append(axisMetrics.Disks, metricsapi.DiskPayload{
			MountPoint:     "/Volumes/Archive",
			Fstype:         "apfs",
			TotalBytes:     4 * 1024 * 1024 * 1024 * 1024,
			UsedBytes:      1 * 1024 * 1024 * 1024 * 1024,
			AvailableBytes: 3 * 1024 * 1024 * 1024 * 1024,
			UsedPercent:    25.0,
		})
		h := NewHandler(testConfig(),
			WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
				return axisMetrics, nil
			}),
			WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
				return healthyMetrics("atlas"), nil
			}),
		)
		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "disk"},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		for _, want := range []string{
			"*Disk status*",
			"/: 50.0% (250.0 GiB / 500.0 GiB, 250.0 GiB free)",
			"/Volumes/Archive: 25.0% (1.0 TiB / 4.0 TiB, 3.0 TiB free)",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("disk reply missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("older peer without disk fields shows unavailable instead of 0%", func(t *testing.T) {
		legacy := &metricsapi.Payload{
			Hostname:      "atlas",
			CPUPercent:    10.0,
			MemoryPercent: 40.0,
		}
		h := NewHandler(testConfig(),
			WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
				return healthyMetrics("axis"), nil
			}),
			WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
				return legacy, nil
			}),
		)
		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "disk atlas"},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		if !strings.Contains(got, "Disk: _unavailable_") {
			t.Errorf("expected unavailable disk text for legacy peer, got:\n%s", got)
		}
		if strings.Contains(got, "0.0%") {
			t.Errorf("fabricated 0.0%% for legacy peer:\n%s", got)
		}
	})

	t.Run("disk failure reports explicit error with mount name", func(t *testing.T) {
		failed := healthyMetrics("axis")
		failed.DiskFailed = true
		failed.DiskMountPoint = "/volume2"
		failed.Disks = nil
		failed.DiskTotalBytes = 0
		h := NewHandler(testConfig(),
			WithLocalMetrics(func(context.Context) (*metricsapi.Payload, error) {
				return failed, nil
			}),
		)
		var diskReply, usageReply string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "disk axis"},
			func(_ context.Context, _, _, text string) error {
				diskReply = text
				return nil
			})
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "usage axis"},
			func(_ context.Context, _, _, text string) error {
				usageReply = text
				return nil
			})
		if !strings.Contains(diskReply, "• /volume2: error (disk telemetry failed)") {
			t.Errorf("expected mount-scoped disk error in disk reply, got:\n%s", diskReply)
		}
		if !strings.Contains(usageReply, "• Disk (/volume2): error (disk telemetry failed)") {
			t.Errorf("expected mount-scoped disk error in usage reply, got:\n%s", usageReply)
		}
	})

	t.Run("malformed peer disks filtered, control chars sanitized, and overflow capped", func(t *testing.T) {
		noisy := healthyMetrics("atlas")
		noisy.Disks = []metricsapi.DiskPayload{
			{MountPoint: "", TotalBytes: 100, UsedPercent: 10},
			{MountPoint: "/zero", TotalBytes: 0, UsedPercent: 0},
		}
		for i := 0; i < maxSlackDisksPerHost+3; i++ {
			noisy.Disks = append(noisy.Disks, metricsapi.DiskPayload{
				MountPoint:     fmt.Sprintf("/mnt/vol%d\ninjected", i),
				TotalBytes:     100 * 1024 * 1024 * 1024,
				UsedBytes:      50 * 1024 * 1024 * 1024,
				AvailableBytes: 50 * 1024 * 1024 * 1024,
				UsedPercent:    50.0,
			})
		}
		h := NewHandler(testConfig(),
			WithPeerFetcher(func(context.Context, config.SlackSocketPeerConfig) (*metricsapi.Payload, error) {
				return noisy, nil
			}),
		)
		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "disk atlas"},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		if strings.Contains(got, "/zero") {
			t.Errorf("zero-capacity mount was not filtered:\n%s", got)
		}
		if strings.Contains(got, "\ninjected") {
			t.Errorf("newline in mount point was not sanitized:\n%s", got)
		}
		if !strings.Contains(got, "_+3 more mount(s)_") {
			t.Errorf("expected overflow summary for >%d mounts, got:\n%s", maxSlackDisksPerHost, got)
		}
	})
}

func TestHandlePurgeSubcommand(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)

	t.Run("all hosts reports local ok and unconfigured peer safely", func(t *testing.T) {
		cfg := testConfig()
		cfg.Health.Disk.Purge = config.DiskPurgeConfig{
			Enabled:         true,
			Command:         []string{"/usr/bin/tmutil", "thinlocalsnapshots", "/System/Volumes/Data", "100000000000", "4"},
			TimeoutSeconds:  60,
			CooldownMinutes: 5,
		}
		calls := 0
		localRunner := diskpurge.NewRunner(cfg,
			diskpurge.WithDiskUsage(func(context.Context, string) (*diskpurge.DiskSnapshot, error) {
				calls++
				if calls == 1 {
					return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 228 * gib, UsedBytes: 206 * gib, AvailableBytes: 22 * gib, UsedPercent: 90.2}, nil
				}
				return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 228 * gib, UsedBytes: 170 * gib, AvailableBytes: 58 * gib, UsedPercent: 74.1}, nil
			}),
			diskpurge.WithCommandExec(func(context.Context, []string) (string, int, error) {
				return "Thinned local snapshots", 0, nil
			}),
		)

		// Peer runs metricsapi without purge enabled (501 -> not_configured).
		peerAPI, err := metricsapi.NewHandler("atlas", "atlas-test-token")
		if err != nil {
			t.Fatal(err)
		}

		h := NewHandler(cfg,
			WithPurgeRunner(localRunner),
			WithHTTPTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				rec := httptest.NewRecorder()
				peerAPI.ServeHTTP(rec, req)
				return rec.Result(), nil
			})),
		)

		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "purge"},
			func(_ context.Context, ch, u, text string) error {
				if ch != "C222" || u != "U111" {
					t.Errorf("reply not ephemeral to invoker: ch=%q u=%q", ch, u)
				}
				got = text
				return nil
			})

		for _, want := range []string{
			"*Disk purge*",
			"*axis*",
			"Status: completed",
			"Disk (/): 90.2% → 74.1% (36.0 GiB freed, 58.0 GiB free)",
			"*atlas*",
			"Status: not configured",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("purge reply missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("peer filter invokes remote POST /purge end-to-end", func(t *testing.T) {
		peerCfg := config.DefaultConfig()
		peerCfg.Server.Name = "atlas"
		peerCfg.Health.Disk.Purge = config.DiskPurgeConfig{
			Enabled:         true,
			Command:         []string{"/usr/bin/true"},
			TimeoutSeconds:  60,
			CooldownMinutes: 5,
		}
		peerCalls := 0
		peerRunner := diskpurge.NewRunner(peerCfg,
			diskpurge.WithDiskUsage(func(context.Context, string) (*diskpurge.DiskSnapshot, error) {
				peerCalls++
				if peerCalls == 1 {
					return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 500 * gib, UsedBytes: 450 * gib, AvailableBytes: 50 * gib, UsedPercent: 90.0}, nil
				}
				return &diskpurge.DiskSnapshot{MountPoint: "/", TotalBytes: 500 * gib, UsedBytes: 400 * gib, AvailableBytes: 100 * gib, UsedPercent: 80.0}, nil
			}),
			diskpurge.WithCommandExec(func(context.Context, []string) (string, int, error) {
				return "done", 0, nil
			}),
		)
		peerAPI, err := metricsapi.NewHandler("atlas", "atlas-test-token", metricsapi.WithPurgeRunner(peerRunner))
		if err != nil {
			t.Fatal(err)
		}

		localCalled := false
		h := NewHandler(testConfig(),
			WithLocalPurger(func(context.Context) (*diskpurge.Result, error) {
				localCalled = true
				return nil, nil
			}),
			WithHTTPTransport(roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.Method != http.MethodPost || req.URL.Path != metricsapi.PurgePath {
					t.Errorf("unexpected peer request: %s %s", req.Method, req.URL.Path)
				}
				rec := httptest.NewRecorder()
				peerAPI.ServeHTTP(rec, req)
				return rec.Result(), nil
			})),
		)

		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "purge atlas"},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		if localCalled {
			t.Error("local purge should not run when host filter is atlas")
		}
		for _, want := range []string{"*atlas*", "Disk (/): 90.0% → 80.0% (50.0 GiB freed, 100.0 GiB free)"} {
			if !strings.Contains(got, want) {
				t.Errorf("peer purge reply missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("cooldown, busy, failure and token redaction formatting", func(t *testing.T) {
		h := NewHandler(testConfig(),
			WithLocalPurger(func(context.Context) (*diskpurge.Result, error) {
				return &diskpurge.Result{
					Hostname:              "axis",
					Status:                diskpurge.StatusCooldown,
					CooldownRemainingSecs: 125,
				}, nil
			}),
			WithPeerPurger(func(context.Context, config.SlackSocketPeerConfig) (*diskpurge.Result, error) {
				return &diskpurge.Result{
					Hostname:   "atlas",
					Status:     diskpurge.StatusFailed,
					DurationMs: 2500,
					Message:    "purge command exited with code 1",
					Output:     "error with xoxb-secret-leak\nline2",
				}, nil
			}),
		)
		var got string
		h.Handle(context.Background(),
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "purge"},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		for _, want := range []string{
			"in cooldown (2m 5s remaining)",
			"Status: failed (purge command exited with code 1, 2.5s)",
			"Details: error with [redacted] line2",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("purge formatting missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "xoxb-secret-leak") {
			t.Errorf("token leaked in purge reply:\n%s", got)
		}
	})

	t.Run("unauthorized purge invocation is rejected without executing", func(t *testing.T) {
		called := false
		h := NewHandler(testConfig(),
			WithLocalPurger(func(context.Context) (*diskpurge.Result, error) {
				called = true
				return &diskpurge.Result{Status: diskpurge.StatusOK}, nil
			}),
		)
		h.Handle(context.Background(),
			Invocation{TeamID: "T999", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "purge"},
			func(context.Context, string, string, string) error {
				t.Error("should not reply to unauthorized purge")
				return nil
			})
		if called {
			t.Error("unauthorized purge executed command")
		}
	})

	t.Run("nil context, busy, missing snapshots, negative delta, and multiline error", func(t *testing.T) {
		h := NewHandler(testConfig(),
			WithLocalPurger(func(context.Context) (*diskpurge.Result, error) {
				return &diskpurge.Result{
					Hostname:   "axis",
					Status:     diskpurge.StatusOK,
					MountPoint: "/",
					DurationMs: 420,
				}, nil
			}),
			WithPeerPurger(func(context.Context, config.SlackSocketPeerConfig) (*diskpurge.Result, error) {
				return nil, errors.New("dial failed\nsecond line with xapp-secret-123")
			}),
		)
		var got string
		// Intentionally pass nil context to verify nil-safety.
		h.Handle(nil, //nolint:staticcheck // explicit nil-context defensive test
			Invocation{TeamID: "T123", ChannelID: "C222", UserID: "U111", Command: "/server-monitor", Text: "purge"},
			func(_ context.Context, _, _, text string) error {
				got = text
				return nil
			})
		for _, want := range []string{
			"Status: completed (420ms)",
			"Disk (/): _unavailable_",
			"Error: dial failed second line with [redacted]",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("reply missing %q:\n%s", want, got)
			}
		}
		if strings.Contains(got, "xapp-secret-123") {
			t.Errorf("token leaked in reply:\n%s", got)
		}

		// Busy and negative/zero freed delta formatting.
		if s := formatFreedDelta(0); s != "0 B freed" {
			t.Errorf("formatFreedDelta(0) = %q", s)
		}
		if s := formatFreedDelta(-2 * 1024 * 1024); s != "-2.0 MiB net" {
			t.Errorf("formatFreedDelta(-2MiB) = %q", s)
		}
		busySection := formatPurgeHostSection(hostPurgeResult{
			DisplayName: "axis",
			Result:      &diskpurge.Result{Status: diskpurge.StatusBusy},
		})
		if !strings.Contains(busySection, "Status: already running") {
			t.Errorf("unexpected busy section:\n%s", busySection)
		}
	})
}
