package notifier

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/jaewoook/server-monitor/internal/models"
)

// SlackChannel dispatches alerts to Slack channels via incoming webhooks.
type SlackChannel struct {
	httpPoster
	webhookURL string
}

// NewSlackChannel creates a new SlackChannel.
func NewSlackChannel(webhookURL string) *SlackChannel {
	return &SlackChannel{
		httpPoster: newHTTPPoster(),
		webhookURL: webhookURL,
	}
}

// Name returns the channel identifier.
func (s *SlackChannel) Name() string {
	return "slack"
}

type slackAttachment struct {
	Color     string `json:"color"`
	Text      string `json:"text"`
	Timestamp int64  `json:"ts,omitempty"`
}

type slackPayload struct {
	Text        string            `json:"text"`
	Attachments []slackAttachment `json:"attachments,omitempty"`
}

// Send dispatches an alert to Slack via incoming webhook.
func (s *SlackChannel) Send(alert *models.Alert) error {
	return s.SendContext(context.Background(), alert)
}

// SendContext dispatches an alert to Slack via incoming webhook, honoring ctx.
func (s *SlackChannel) SendContext(ctx context.Context, alert *models.Alert) error {
	if alert == nil {
		return errors.New("alert cannot be nil")
	}
	if s.webhookURL == "" {
		return errors.New("slack webhook URL is not configured")
	}

	status, respBody, err := s.postJSON(ctx, s.webhookURL, buildSlackPayload(alert), nil)
	if err != nil {
		return fmt.Errorf("slack request failed: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("slack api error (status %d): %s", status, string(respBody))
	}

	return nil
}

func slackLevelColor(level models.AlertLevel) string {
	switch level {
	case models.AlertLevelCritical:
		return "danger"
	case models.AlertLevelWarning:
		return "warning"
	case models.AlertLevelResolved:
		return "good"
	default:
		return "#3498DB"
	}
}

func buildSlackPayload(alert *models.Alert) slackPayload {
	escape := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
	title := alert.Title
	if alert.Hostname != "" {
		// The daemon already prefixes its alert titles with the host.
		title = alert.Hostname + " · " + strings.TrimPrefix(title, "["+alert.Hostname+"] ")
	}

	details := alert.Message
	switch {
	case alert.MetricName == models.RuleCPUPlunge:
		// The current value is CPU usage, while the threshold is the size of the drop.
		details = fmt.Sprintf("Current CPU: %s · Drop threshold: %.2f pp",
			alert.FormatValue(alert.CurrentValue), alert.ThresholdValue)
		if alert.Message != "" {
			details += "\n" + alert.Message
		}
	case alert.ThresholdValue > 0:
		details = fmt.Sprintf("Current: %s · Threshold: %s",
			alert.FormatValue(alert.CurrentValue), alert.FormatValue(alert.ThresholdValue))
	}
	if alert.Purgeable != nil {
		if details != "" {
			details += "\n"
		}
		details += models.FormatPurgeable(alert.Purgeable.Bytes)
		if alert.Purgeable.MountPoint != "" {
			details += " (" + alert.Purgeable.MountPoint + ")"
		}
	}
	if temperatures := alert.FormatTemperatures(); temperatures != "" {
		if details != "" {
			details += "\n"
		}
		details += temperatures
	}

	return slackPayload{
		Text: fmt.Sprintf("*[%s] %s*", alert.Level, escape.Replace(title)),
		Attachments: []slackAttachment{{
			Color:     slackLevelColor(alert.Level),
			Text:      escape.Replace(details),
			Timestamp: alert.Timestamp.Unix(),
		}},
	}
}
