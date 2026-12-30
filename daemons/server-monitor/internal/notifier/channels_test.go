package notifier

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jaewoook/server-monitor/internal/alert"
	"github.com/jaewoook/server-monitor/internal/config"
	"github.com/jaewoook/server-monitor/internal/detector"
	"github.com/jaewoook/server-monitor/internal/digest"
	"github.com/jaewoook/server-monitor/internal/models"
)

func TestDiscordChannel(t *testing.T) {
	tests := []struct {
		name          string
		level         models.AlertLevel
		expectedColor int
	}{
		{"critical", models.AlertLevelCritical, 16711680}, // Red
		{"warning", models.AlertLevelWarning, 16776960},   // Yellow
		{"resolved", models.AlertLevelResolved, 65280},    // Green
		{"info", models.AlertLevelInfo, 3447003},          // Blue
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var receivedPayload discordPayload

			ch := NewDiscordChannel("http://localhost/discord")
			ch.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(body, &receivedPayload); err != nil {
					t.Errorf("failed to unmarshal discord body: %v", err)
				}
				return &http.Response{
					StatusCode: http.StatusNoContent,
					Body:       io.NopCloser(strings.NewReader("")),
					Header:     make(http.Header),
				}, nil
			})

			if ch.Name() != "discord" {
				t.Errorf("expected channel name 'discord', got '%s'", ch.Name())
			}

			alert := &models.Alert{
				Title:          "Memory High",
				Message:        "Memory usage above 90%",
				Level:          tt.level,
				MetricName:     "Memory",
				CurrentValue:   91.5,
				ThresholdValue: 90.0,
				Timestamp:      time.Now(),
				Hostname:       "worker-1",
				TopProcesses: []models.ProcessInfo{
					{PID: 200, Name: "postgres", CPUPercent: 12.0, MemoryPercent: 45.0},
				},
			}

			if err := ch.Send(alert); err != nil {
				t.Fatalf("unexpected send error: %v", err)
			}

			if len(receivedPayload.Embeds) != 1 {
				t.Fatalf("expected 1 embed, got %d", len(receivedPayload.Embeds))
			}
			embed := receivedPayload.Embeds[0]
			if embed.Color != tt.expectedColor {
				t.Errorf("expected color %d, got %d", tt.expectedColor, embed.Color)
			}
			if !strings.Contains(embed.Title, "Memory High") {
				t.Errorf("expected title to contain 'Memory High', got '%s'", embed.Title)
			}
			if embed.Description != "Memory usage above 90%" {
				t.Errorf("expected description 'Memory usage above 90%%', got '%s'", embed.Description)
			}

			// Check for top processes field
			foundTopProcs := false
			for _, f := range embed.Fields {
				if f.Name == "Top Processes" && strings.Contains(f.Value, "postgres") {
					foundTopProcs = true
				}
			}
			if !foundTopProcs {
				t.Errorf("expected top processes field containing 'postgres'")
			}
		})
	}
}

func TestDiscordChannelErrors(t *testing.T) {
	// Nil alert
	ch := NewDiscordChannel("http://example.com")
	if err := ch.Send(nil); err == nil {
		t.Error("expected error for nil alert")
	}

	// Missing URL
	chEmpty := NewDiscordChannel("")
	if err := chEmpty.Send(&models.Alert{Title: "Test"}); err == nil {
		t.Error("expected error for empty webhook URL")
	}

	// HTTP error response
	chErr := NewDiscordChannel("http://localhost/discord")
	chErr.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusUnauthorized,
			Body:       io.NopCloser(strings.NewReader(`{"message": "Invalid Webhook Token"}`)),
			Header:     make(http.Header),
		}, nil
	})

	err := chErr.Send(&models.Alert{Title: "Test"})
	if err == nil {
		t.Error("expected error on HTTP 401 response")
	}
	if !strings.Contains(err.Error(), "Invalid Webhook Token") {
		t.Errorf("expected error message to contain 'Invalid Webhook Token', got: %v", err)
	}
}

func TestDiscordChannelTopProcessesTruncation(t *testing.T) {
	var receivedPayload discordPayload

	ch := NewDiscordChannel("http://localhost/discord")
	ch.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &receivedPayload); err != nil {
			t.Errorf("failed to unmarshal discord body: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusNoContent,
			Body:       io.NopCloser(strings.NewReader("")),
			Header:     make(http.Header),
		}, nil
	}))

	// Generate 50 processes so table exceeds 1000 runes
	procs := make([]models.ProcessInfo, 50)
	for i := range procs {
		procs[i] = models.ProcessInfo{
			PID:           int32(1000 + i),
			Name:          "long-process-name",
			CPUPercent:    25.5,
			MemoryPercent: 12.3,
		}
	}

	alert := &models.Alert{
		Title:        "High Process Load",
		Message:      "Too many heavy processes",
		Level:        models.AlertLevelWarning,
		TopProcesses: procs,
	}

	if err := ch.Send(alert); err != nil {
		t.Fatalf("unexpected send error: %v", err)
	}

	if len(receivedPayload.Embeds) != 1 {
		t.Fatalf("expected 1 embed, got %d", len(receivedPayload.Embeds))
	}

	embed := receivedPayload.Embeds[0]
	var topProcsField *discordField
	for i := range embed.Fields {
		if embed.Fields[i].Name == "Top Processes" {
			topProcsField = &embed.Fields[i]
			break
		}
	}

	if topProcsField == nil {
		t.Fatalf("expected Top Processes field in embed")
	}

	valRunes := []rune(topProcsField.Value)
	if len(valRunes) > 1024 {
		t.Errorf("field value exceeded Discord 1024 limit: %d runes", len(valRunes))
	}
	if !strings.HasPrefix(topProcsField.Value, "```\n") || !strings.HasSuffix(topProcsField.Value, "\n```") {
		t.Errorf("expected field value to be enclosed in code block, got: %q", topProcsField.Value)
	}
	innerTable := strings.TrimSuffix(strings.TrimPrefix(topProcsField.Value, "```\n"), "\n```")
	if len([]rune(innerTable)) > 1000 {
		t.Errorf("expected inner table length <= 1000 runes, got %d", len([]rune(innerTable)))
	}
	if !strings.HasSuffix(innerTable, "...") {
		t.Errorf("expected inner table to end with '...', got: %q", innerTable[len(innerTable)-10:])
	}
}

func TestSlackChannel(t *testing.T) {
	tests := []struct {
		name          string
		level         models.AlertLevel
		expectedColor string
	}{
		{"critical", models.AlertLevelCritical, "danger"},
		{"warning", models.AlertLevelWarning, "warning"},
		{"resolved", models.AlertLevelResolved, "good"},
		{"info", models.AlertLevelInfo, "#3498DB"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var receivedPayload slackPayload

			ch := NewSlackChannel("http://localhost/slack")
			ch.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				body, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(body, &receivedPayload); err != nil {
					t.Errorf("failed to unmarshal slack body: %v", err)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader("ok")),
					Header:     make(http.Header),
				}, nil
			})

			if ch.Name() != "slack" {
				t.Errorf("expected channel name 'slack', got '%s'", ch.Name())
			}

			alert := &models.Alert{
				Title:          "[db-server] Disk Full",
				Message:        "Disk at 95%",
				Level:          tt.level,
				MetricName:     "Disk",
				CurrentValue:   95.0,
				ThresholdValue: 85.0,
				Timestamp:      time.Now(),
				Hostname:       "db-server",
				TopProcesses: []models.ProcessInfo{
					{PID: 12, Name: "influxd", CPUPercent: 4.2, MemoryPercent: 18.0},
				},
			}

			if err := ch.Send(alert); err != nil {
				t.Fatalf("unexpected send error: %v", err)
			}

			if len(receivedPayload.Attachments) != 1 {
				t.Fatalf("expected 1 attachment, got %d", len(receivedPayload.Attachments))
			}
			att := receivedPayload.Attachments[0]
			if att.Color != tt.expectedColor {
				t.Errorf("expected color '%s', got '%s'", tt.expectedColor, att.Color)
			}
			wantHeading := "*[" + string(tt.level) + "] db-server · Disk Full*"
			if receivedPayload.Text != wantHeading {
				t.Errorf("heading = %q, want %q", receivedPayload.Text, wantHeading)
			}
			if want := "Current: 95.00% · Threshold: 85.00%"; att.Text != want {
				t.Errorf("details = %q, want %q", att.Text, want)
			}
		})
	}
}

func TestSlackPurgeableDiskAlerts(t *testing.T) {
	cfg := &config.Config{}
	cfg.Health.Disk.Enabled = true
	cfg.Health.Disk.ThresholdPercent = 85
	d := detector.New(cfg)
	mgr := alert.NewManager("axis", nil, true)
	for _, tc := range []struct {
		percent           float64
		purgeable         uint64
		level             models.AlertLevel
		current, estimate string
	}{
		{90, 20 << 30, models.AlertLevelCritical, "90.00%", "20.0 GiB"},
		{80, 0, models.AlertLevelResolved, "80.00%", "0 B"},
	} {
		m := &models.SystemMetrics{
			DiskMountPoint: "/", DiskTotalBytes: 100 << 30,
			DiskPercent: tc.percent, DiskPurgeableBytes: &tc.purgeable,
		}
		alerts := mgr.ProcessEvents(d.Evaluate(m), m)
		if len(alerts) != 1 || alerts[0].Level != tc.level {
			t.Fatalf("unexpected events: %+v", alerts)
		}
		got := buildSlackPayload(&alerts[0]).Attachments[0].Text
		if !strings.Contains(got, "Current: "+tc.current+" · Threshold: 85.00%") ||
			!strings.Contains(got, "Purgeable (estimated): "+tc.estimate) {
			t.Errorf("wrong %s details: %s", tc.level, got)
		}
	}
}

func TestSlackPurgeableDigestOmitted(t *testing.T) {
	m := models.SystemMetrics{
		DiskMountPoint: "/", DiskTotalBytes: 100 << 30, DiskPurgeableBytes: new(uint64(2 << 30)),
		Disks: []models.DiskUsage{
			{MountPoint: "/", TotalBytes: 100 << 30, PurgeableBytes: new(uint64(2 << 30))},
			{MountPoint: "/Volumes/Other", TotalBytes: 10 << 30, PurgeableBytes: new(uint64(1 << 30))},
		},
	}
	a, err := digest.New("axis", time.Hour).BuildDigest(time.Now(), &m)
	if err != nil {
		t.Fatal(err)
	}
	got := buildSlackPayload(a).Attachments[0].Text
	if strings.Contains(got, "Purgeable") || !strings.Contains(got, "Uptime:") {
		t.Errorf("Slack digest must omit purgeable estimates:\n%s", got)
	}
	if strings.Contains(a.Message, "Purgeable") {
		t.Error("changed non-Slack digest")
	}
}

func TestSlackPayloadDetails(t *testing.T) {
	tests := []struct {
		name  string
		alert models.Alert
		want  string
	}{
		{
			name: "CPU plunge distinguishes load from drop",
			alert: models.Alert{
				MetricName:     models.RuleCPUPlunge,
				CurrentValue:   8,
				ThresholdValue: 40,
				Message:        "CPU dropped from 62% to 8%",
			},
			want: "Current CPU: 8.00% · Drop threshold: 40.00 pp\nCPU dropped from 62% to 8%",
		},
		{
			name: "lifecycle has no fabricated metric",
			alert: models.Alert{
				Title:   "Server Monitor Online",
				Level:   models.AlertLevelResolved,
				Message: "Monitoring is active",
			},
			want: "Monitoring is active",
		},
		{
			name: "digest retains its summary",
			alert: models.Alert{
				MetricName:   "System",
				CurrentValue: 11,
				Message:      "CPU 11% | RAM 55% & Disk 65%",
			},
			want: "CPU 11% | RAM 55% &amp; Disk 65%",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			payload := buildSlackPayload(&tt.alert)
			if got := payload.Attachments[0].Text; got != tt.want {
				t.Errorf("details = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSlackChannelErrors(t *testing.T) {
	// Nil alert
	ch := NewSlackChannel("http://example.com")
	if err := ch.Send(nil); err == nil {
		t.Error("expected error for nil alert")
	}

	// Missing URL
	chEmpty := NewSlackChannel("")
	if err := chEmpty.Send(&models.Alert{Title: "Test"}); err == nil {
		t.Error("expected error for empty webhook URL")
	}

	// HTTP error response
	chErr := NewSlackChannel("http://localhost/slack")
	chErr.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusNotFound,
			Body:       io.NopCloser(strings.NewReader("channel_not_found")),
			Header:     make(http.Header),
		}, nil
	})

	err := chErr.Send(&models.Alert{Title: "Test"})
	if err == nil {
		t.Error("expected error on HTTP 404 response")
	}
	if !strings.Contains(err.Error(), "channel_not_found") {
		t.Errorf("expected error message to contain 'channel_not_found', got: %v", err)
	}
}

func TestWebhookChannel(t *testing.T) {
	var receivedAlert models.Alert
	var userAgent string
	var contentType string

	ch := NewWebhookChannel("http://localhost/webhook")
	ch.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		userAgent = r.Header.Get("User-Agent")
		contentType = r.Header.Get("Content-Type")
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &receivedAlert); err != nil {
			t.Errorf("failed to unmarshal alert payload: %v", err)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	})

	if ch.Name() != "webhook" {
		t.Errorf("expected channel name 'webhook', got '%s'", ch.Name())
	}

	alert := &models.Alert{
		Title:          "CPU Plunge",
		Message:        "CPU plunged 45%",
		Level:          models.AlertLevelCritical,
		MetricName:     "CPU",
		CurrentValue:   12.0,
		ThresholdValue: 40.0,
		Timestamp:      time.Now(),
		Hostname:       "node-2",
	}

	if err := ch.Send(alert); err != nil {
		t.Fatalf("unexpected send error: %v", err)
	}

	if contentType != "application/json" {
		t.Errorf("expected Content-Type application/json, got '%s'", contentType)
	}
	if userAgent != "server-monitor/1.0" {
		t.Errorf("expected User-Agent server-monitor/1.0, got '%s'", userAgent)
	}
	if receivedAlert.Title != "CPU Plunge" || receivedAlert.Hostname != "node-2" {
		t.Errorf("unexpected deserialized alert: %+v", receivedAlert)
	}
}

func TestWebhookChannelErrors(t *testing.T) {
	// Nil alert
	ch := NewWebhookChannel("http://example.com")
	if err := ch.Send(nil); err == nil {
		t.Error("expected error for nil alert")
	}

	// Missing URL
	chEmpty := NewWebhookChannel("")
	if err := chEmpty.Send(&models.Alert{Title: "Test"}); err == nil {
		t.Error("expected error for empty webhook URL")
	}

	// HTTP error response
	chErr := NewWebhookChannel("http://localhost/webhook")
	chErr.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusInternalServerError,
			Body:       io.NopCloser(strings.NewReader("internal database failure")),
			Header:     make(http.Header),
		}, nil
	})

	err := chErr.Send(&models.Alert{Title: "Test"})
	if err == nil {
		t.Error("expected error on HTTP 500 response")
	}
	if !strings.Contains(err.Error(), "internal database failure") {
		t.Errorf("expected error message to contain 'internal database failure', got: %v", err)
	}
}

func TestEmailChannel(t *testing.T) {
	var sentAddr string
	var sentFrom string
	var sentTo []string
	var sentMsg []byte
	var capturedAuth smtp.Auth

	mockSend := func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		sentAddr = addr
		capturedAuth = a
		sentFrom = from
		sentTo = to
		sentMsg = msg
		return nil
	}

	cfg := EmailOptions{
		SMTPHost: "smtp.example.com",
		SMTPPort: 587,
		UseTLS:   true,
		Username: "alert-bot@example.com",
		Password: "secretpassword",
		ToEmail:  "sysadmin@example.com",
	}

	ch := NewEmailChannel(cfg)
	ch.sendMailFunc = mockSend

	if ch.Name() != "email" {
		t.Errorf("expected channel name 'email', got '%s'", ch.Name())
	}

	alert := &models.Alert{
		Title:          "Memory Spike",
		Message:        "Memory reached 92%",
		Level:          models.AlertLevelCritical,
		MetricName:     "Memory",
		CurrentValue:   92.0,
		ThresholdValue: 90.0,
		Timestamp:      time.Now(),
		Hostname:       "prod-srv-01",
		TopProcesses: []models.ProcessInfo{
			{PID: 1001, Name: "redis-server", CPUPercent: 5.5, MemoryPercent: 78.2},
		},
	}

	if err := ch.Send(alert); err != nil {
		t.Fatalf("unexpected error sending email: %v", err)
	}

	if sentAddr != "smtp.example.com:587" {
		t.Errorf("expected addr 'smtp.example.com:587', got '%s'", sentAddr)
	}
	if sentFrom != "alert-bot@example.com" {
		t.Errorf("expected from 'alert-bot@example.com', got '%s'", sentFrom)
	}
	if len(sentTo) != 1 || sentTo[0] != "sysadmin@example.com" {
		t.Errorf("expected to ['sysadmin@example.com'], got %v", sentTo)
	}
	if capturedAuth == nil {
		t.Error("expected auth to be initialized with username/password")
	}

	msgStr := string(sentMsg)
	if !strings.Contains(msgStr, "Subject: [CRITICAL] prod-srv-01 - Memory Spike") {
		t.Errorf("missing or invalid subject header: %s", msgStr)
	}
	if !strings.Contains(msgStr, "To: sysadmin@example.com") {
		t.Errorf("missing or invalid To header: %s", msgStr)
	}
	if !strings.Contains(msgStr, "redis-server") {
		t.Errorf("missing top process in email body: %s", msgStr)
	}
}

func TestEmailChannelErrors(t *testing.T) {
	// Nil alert
	ch := NewEmailChannel(EmailOptions{})
	if err := ch.Send(nil); err == nil {
		t.Error("expected error for nil alert")
	}

	// Missing SMTP host
	chNoHost := NewEmailChannel(EmailOptions{ToEmail: "test@example.com"})
	if err := chNoHost.Send(&models.Alert{Title: "Test"}); err == nil {
		t.Error("expected error for missing SMTP host")
	}

	// Missing ToEmail
	chNoTo := NewEmailChannel(EmailOptions{SMTPHost: "smtp.example.com"})
	if err := chNoTo.Send(&models.Alert{Title: "Test"}); err == nil {
		t.Error("expected error for missing ToEmail")
	}

	// Send failure
	chFail := NewEmailChannel(EmailOptions{
		SMTPHost: "smtp.example.com",
		SMTPPort: 25,
		ToEmail:  "test@example.com",
	})
	chFail.sendMailFunc = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		return errors.New("connection refused")
	}

	err := chFail.Send(&models.Alert{Title: "Test"})
	if err == nil {
		t.Error("expected error when sendMailFunc fails")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("expected connection refused error, got: %v", err)
	}
}

func TestEmailChannelTimeout(t *testing.T) {
	ch := NewEmailChannel(EmailOptions{
		SMTPHost: "smtp.example.com",
		SMTPPort: 587,
		ToEmail:  "test@example.com",
	})
	ch.timeout = 50 * time.Millisecond
	ch.sendMailFunc = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		time.Sleep(200 * time.Millisecond)
		return nil
	}

	err := ch.Send(&models.Alert{Title: "Test"})
	if err == nil {
		t.Fatal("expected error on timeout, got nil")
	}
	if !strings.Contains(err.Error(), "timed out after") {
		t.Errorf("expected error to mention timeout, got: %v", err)
	}
}

func TestFormatProcessesTableRuneSafe(t *testing.T) {
	// Korean/multi-byte UTF-8 process name with > 16 runes (20 runes)
	procs := []models.ProcessInfo{
		{PID: 1, Name: "이것은매우긴프로세스이름입니다정말로길다", CPUPercent: 50.0, MemoryPercent: 10.0},
	}
	table := formatProcessesTable(procs)
	if !strings.Contains(table, "이것은매우긴프로세스이름입...") {
		t.Errorf("expected rune-safe truncation with ellipsis, got table: %s", table)
	}
}

func TestChannelsFormatTemperatureUnitCelsius(t *testing.T) {
	tempAlert := &models.Alert{
		Title:          "CPU Temperature Alert",
		Message:        "CPU temperature high",
		Level:          models.AlertLevelCritical,
		MetricName:     models.RuleCPUTemp,
		CurrentValue:   82.5,
		ThresholdValue: 75.0,
		Unit:           "°C",
		Timestamp:      time.Now(),
		Hostname:       "mac-mini",
	}

	// Discord
	var discordBody string
	dCh := NewDiscordChannel("http://localhost/discord")
	dCh.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		discordBody = string(b)
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	}))
	if err := dCh.Send(tempAlert); err != nil {
		t.Fatalf("discord send failed: %v", err)
	}
	if !strings.Contains(discordBody, "82.50°C") || !strings.Contains(discordBody, "75.00°C") {
		t.Errorf("expected Celsius units in discord payload, got: %s", discordBody)
	}

	// Slack
	var slackBody string
	sCh := NewSlackChannel("http://localhost/slack")
	sCh.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		slackBody = string(b)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
	}))
	if err := sCh.Send(tempAlert); err != nil {
		t.Fatalf("slack send failed: %v", err)
	}
	if !strings.Contains(slackBody, "82.50°C") || !strings.Contains(slackBody, "75.00°C") {
		t.Errorf("expected Celsius units in slack payload, got: %s", slackBody)
	}

	// Email + FromEmail
	var emailFrom, emailBody string
	eCh := NewEmailChannel(EmailOptions{
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		Username:  "smtp-user@example.com",
		FromEmail: "noreply-monitor@example.com",
		ToEmail:   "ops@example.com",
	})
	eCh.sendMailFunc = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		emailFrom = from
		emailBody = string(msg)
		return nil
	}
	if err := eCh.Send(tempAlert); err != nil {
		t.Fatalf("email send failed: %v", err)
	}
	if emailFrom != "noreply-monitor@example.com" {
		t.Errorf("expected FromEmail 'noreply-monitor@example.com', got %q", emailFrom)
	}
	if !strings.Contains(emailBody, "82.50°C") || !strings.Contains(emailBody, "75.00°C") {
		t.Errorf("expected Celsius units in email body, got: %s", emailBody)
	}
}

func TestHTTPPosterRetriesTransientFailures(t *testing.T) {
	var attempts int
	ch := NewWebhookChannel("http://localhost/webhook")
	ch.retryBaseDelay = 1 * time.Millisecond
	ch.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: io.NopCloser(strings.NewReader("rate limited")), Header: make(http.Header)}, nil
		}
		if attempts == 2 {
			return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: io.NopCloser(strings.NewReader("unavailable")), Header: make(http.Header)}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
	}))

	if err := ch.Send(&models.Alert{Title: "Retry Test"}); err != nil {
		t.Fatalf("expected retry to succeed on attempt 3, got: %v", err)
	}
	if attempts != 3 {
		t.Errorf("expected 3 attempts, got %d", attempts)
	}

	// Non-retryable 400 must fail on first attempt
	attempts = 0
	ch.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader("bad request")), Header: make(http.Header)}, nil
	}))
	if err := ch.Send(&models.Alert{Title: "No Retry"}); err == nil {
		t.Fatal("expected error on HTTP 400")
	}
	if attempts != 1 {
		t.Errorf("expected 1 attempt for non-retryable 400, got %d", attempts)
	}
}

func TestHTTPPosterRetriesAfterSingleAttemptTimeout(t *testing.T) {
	var attempts int
	ch := NewWebhookChannel("http://localhost/webhook")
	ch.attemptTimeout = 20 * time.Millisecond
	ch.retryBaseDelay = 1 * time.Millisecond
	ch.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
	}))

	if err := ch.Send(&models.Alert{Title: "Timeout Retry"}); err != nil {
		t.Fatalf("expected retry after single-attempt timeout to succeed, got: %v", err)
	}
	if attempts != 2 {
		t.Errorf("expected 2 attempts, got %d", attempts)
	}
}

func TestEmailChannelSanitizesCRLFHeaders(t *testing.T) {
	var rawMsg string
	ch := NewEmailChannel(EmailOptions{
		SMTPHost:  "smtp.example.com",
		SMTPPort:  587,
		FromEmail: "from@example.com\r\nBcc: evil@example.com",
		ToEmail:   "to@example.com",
	})
	ch.sendMailFunc = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		rawMsg = string(msg)
		return nil
	}

	err := ch.Send(&models.Alert{
		Title:    "CPU High\r\nX-Injected: bad",
		Hostname: "srv-1\nX-Other: bad",
		Level:    models.AlertLevelCritical,
	})
	if err != nil {
		t.Fatalf("unexpected send error: %v", err)
	}
	headerBlock := strings.SplitN(rawMsg, "\r\n\r\n", 2)[0]
	for _, line := range strings.Split(headerBlock, "\r\n") {
		if strings.HasPrefix(line, "Bcc:") || strings.HasPrefix(line, "X-Injected:") || strings.HasPrefix(line, "X-Other:") {
			t.Errorf("CRLF header injection succeeded; unexpected header line: %q", line)
		}
	}
}

func TestChannelsIncludeTemperatureOnResourceAlerts(t *testing.T) {
	cpuAlert := &models.Alert{
		Title:          "CPU Spike Alert",
		Message:        "CPU usage high",
		Level:          models.AlertLevelCritical,
		MetricName:     models.RuleCPUSpike,
		CurrentValue:   93.5,
		ThresholdValue: 85.0,
		Unit:           "%",
		HasCPUTemp:     true,
		CPUTempCelsius: 68.5,
		HasGPUTemp:     true,
		GPUTempCelsius: 54.0,
		Timestamp:      time.Now(),
		Hostname:       "srv-1",
	}

	const expectedTemp = "CPU 68.5°C, GPU 54.0°C"

	// Telegram
	var tgBody string
	tCh := NewTelegramChannelWithEndpoint("token", "123", "http://localhost/tg")
	tCh.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		tgBody = string(b)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: make(http.Header)}, nil
	}))
	if err := tCh.Send(cpuAlert); err != nil {
		t.Fatalf("telegram send failed: %v", err)
	}
	if !strings.Contains(tgBody, expectedTemp) {
		t.Errorf("expected temperature %q in telegram payload, got: %s", expectedTemp, tgBody)
	}

	// Discord
	var discordBody string
	dCh := NewDiscordChannel("http://localhost/discord")
	dCh.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		discordBody = string(b)
		return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
	}))
	if err := dCh.Send(cpuAlert); err != nil {
		t.Fatalf("discord send failed: %v", err)
	}
	if !strings.Contains(discordBody, expectedTemp) {
		t.Errorf("expected temperature %q in discord payload, got: %s", expectedTemp, discordBody)
	}

	// Slack
	var slackBody string
	sCh := NewSlackChannel("http://localhost/slack")
	sCh.SetTransport(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		slackBody = string(b)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("ok")), Header: make(http.Header)}, nil
	}))
	if err := sCh.Send(cpuAlert); err != nil {
		t.Fatalf("slack send failed: %v", err)
	}
	if !strings.Contains(slackBody, expectedTemp) {
		t.Errorf("expected temperature %q in slack payload, got: %s", expectedTemp, slackBody)
	}

	// Email
	var emailBody string
	eCh := NewEmailChannel(EmailOptions{SMTPHost: "smtp.example.com", SMTPPort: 587, ToEmail: "ops@example.com"})
	eCh.sendMailFunc = func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		emailBody = string(msg)
		return nil
	}
	if err := eCh.Send(cpuAlert); err != nil {
		t.Fatalf("email send failed: %v", err)
	}
	if !strings.Contains(emailBody, expectedTemp) {
		t.Errorf("expected temperature %q in email body, got: %s", expectedTemp, emailBody)
	}
}

func TestWebhookChannelsRedactSecretURLOnTransportError(t *testing.T) {
	const slackSecret = "T000/B000/SECRET_SLACK_PATH"
	sCh := NewSlackChannel("https://hooks.slack.com/services/" + slackSecret)
	sCh.maxRetries = 0
	sCh.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp timeout")
	}))
	err := sCh.Send(&models.Alert{Title: "Test"})
	if err == nil {
		t.Fatal("expected slack transport error")
	}
	if strings.Contains(err.Error(), slackSecret) {
		t.Errorf("slack webhook secret leaked: %v", err)
	}

	const discordSecret = "999999/SECRET_DISCORD_TOKEN"
	dCh := NewDiscordChannel("https://discord.com/api/webhooks/" + discordSecret)
	dCh.maxRetries = 0
	dCh.SetTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("dial tcp timeout")
	}))
	err = dCh.Send(&models.Alert{Title: "Test"})
	if err == nil {
		t.Fatal("expected discord transport error")
	}
	if strings.Contains(err.Error(), discordSecret) {
		t.Errorf("discord webhook secret leaked: %v", err)
	}
}

func TestEmailChannelRejectsPlaintextDowngradeWhenUseTLS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("failed to listen: %v", err)
	}

	serverDone := make(chan struct{})
	defer func() {
		_ = ln.Close()
		<-serverDone
	}()

	// Minimal fake SMTP server that does NOT advertise STARTTLS.
	go func() {
		defer close(serverDone)
		conn, acceptErr := ln.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = io.WriteString(conn, "220 fake-smtp ESMTP\r\n")
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			line := scanner.Text()
			switch {
			case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
				_, _ = io.WriteString(conn, "250-fake-smtp\r\n250 PIPELINING\r\n")
			case strings.HasPrefix(line, "QUIT"):
				_, _ = io.WriteString(conn, "221 bye\r\n")
				return
			}
		}
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}

	ch := NewEmailChannel(EmailOptions{
		SMTPHost: host,
		SMTPPort: port,
		UseTLS:   true,
		ToEmail:  "ops@example.com",
	})
	err = ch.Send(&models.Alert{Title: "Test", Level: models.AlertLevelWarning})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected STARTTLS error when server lacks TLS, got: %v", err)
	}
}
