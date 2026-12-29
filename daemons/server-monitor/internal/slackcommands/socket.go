package slackcommands

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/slack-go/slack"
	"github.com/slack-go/slack/socketmode"

	"github.com/jaewoook/server-monitor/internal/config"
)

const (
	// ackTimeout bounds the Socket Mode envelope acknowledgement so a wedged
	// WebSocket write cannot block the event loop forever. Slack shows users
	// an operation_timeout error if the ack is late, so acks are issued
	// promptly on receipt.
	ackTimeout = 2 * time.Second
	// invalidAuthBackoff is how long Run waits before retrying after Slack
	// rejects the app-level token.
	invalidAuthBackoff = 30 * time.Second
	// maxConcurrentCommands bounds concurrent slash-command executions so a
	// burst cannot spawn unbounded peer fetches.
	maxConcurrentCommands = 8
)

// socketmodeAck acknowledges one Socket Mode request envelope. Tests override
// it to avoid a live WebSocket connection.
var socketmodeAck = func(ctx context.Context, client *socketmode.Client, envelopeID string) error {
	if client == nil || envelopeID == "" {
		return errors.New("cannot ack without a socket mode client and envelope id")
	}
	return client.AckCtx(ctx, envelopeID, nil)
}

// listener is the subset of the socketmode handler used by Run; tests inject
// a fake to exercise command dispatch without a WebSocket connection.
type listener interface {
	RunEventLoopContext(ctx context.Context) error
	HandleSlashCommand(command string, f socketmode.SocketmodeHandlerFunc)
	HandleDefault(f socketmode.SocketmodeHandlerFunc)
}

// discardLogger satisfies the Slack client's logger interface while ensuring
// library internals can never echo tokens or response URLs into daemon output.
type discardLogger struct{}

func (discardLogger) Output(int, string) error { return nil }

func newSlackAPI(cfg config.SlackSocketConfig, options ...slack.Option) *slack.Client {
	defaults := []slack.Option{
		slack.OptionAppLevelToken(cfg.AppToken),
		slack.OptionHTTPClient(&http.Client{Timeout: 30 * time.Second}),
		slack.OptionLog(discardLogger{}),
	}
	return slack.New(cfg.BotToken, append(defaults, options...)...)
}

// newListener builds the real Slack Socket Mode handler.
var newListener = func(cfg *config.Config) listener {
	client := socketmode.New(
		newSlackAPI(cfg.Notifications.Commands),
		socketmode.OptionLog(log.New(io.Discard, "slack-socketmode: ", log.Lshortfile)),
	)
	return socketmode.NewSocketmodeHandler(client)
}

// Run starts the Slack Socket Mode slash-command listener and blocks until
// ctx is canceled. It returns nil on clean cancellation and an error when
// configuration is invalid or the connection fails fatally.
func Run(ctx context.Context, cfg *config.Config, logger *log.Logger, opts ...Option) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sc := cfg.Notifications.Commands
	if !sc.Enabled {
		return errors.New("slack commands are not enabled")
	}
	if strings.TrimSpace(sc.AppToken) == "" || strings.TrimSpace(sc.BotToken) == "" {
		return errors.New("notifications.slack_commands requires app_token and bot_token")
	}
	if strings.TrimSpace(sc.TeamID) == "" {
		return errors.New("notifications.slack_commands requires team_id")
	}

	allOpts := make([]Option, 0, len(opts)+1)
	allOpts = append(allOpts, WithLogger(logger))
	allOpts = append(allOpts, opts...)
	handler := NewHandler(cfg, allOpts...)
	logf := func(format string, args ...any) {
		if logger != nil {
			logger.Printf(format, args...)
		}
	}

	cmdSem := make(chan struct{}, maxConcurrentCommands)
	var cmdWG sync.WaitGroup
	defer cmdWG.Wait()

	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return nil
		}
		if attempt > 0 {
			// Back off before reconnecting after a fatal socket mode error so
			// a persistent outage cannot hot-loop the daemon.
			timer := time.NewTimer(invalidAuthBackoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}

		l := newListener(cfg)
		l.HandleDefault(func(*socketmode.Event, *socketmode.Client) {})
		l.HandleSlashCommand(sc.Command.Name, func(evt *socketmode.Event, client *socketmode.Client) {
			inv, ok := evt.Data.(slack.SlashCommand)
			if !ok {
				return
			}

			// Acknowledge promptly so Slack never shows an operation_timeout
			// while slow host telemetry is collected.
			if evt.Request != nil && evt.Request.EnvelopeID != "" {
				ackCtx, cancel := context.WithTimeout(context.Background(), ackTimeout)
				err := socketmodeAck(ackCtx, client, evt.Request.EnvelopeID)
				cancel()
				if err != nil {
					logf("[slack-commands] envelope acknowledgement failed")
				}
			}

			respond := ephemeralResponder(client)
			if inv.ResponseURL != "" {
				// The temporary command response URL works even where the bot
				// cannot post (e.g. DMs) and keeps replies private.
				respond = responseURLResponder(inv.ResponseURL)
			}

			req := Invocation{
				TeamID:    inv.TeamID,
				ChannelID: inv.ChannelID,
				UserID:    inv.UserID,
				Command:   inv.Command,
				Text:      inv.Text,
			}

			select {
			case cmdSem <- struct{}{}:
				cmdWG.Add(1)
				go func() {
					defer cmdWG.Done()
					defer func() { <-cmdSem }()
					handler.Handle(ctx, req, respond)
				}()
			default:
				logf("[slack-commands] dropping slash command: too many concurrent requests")
			}
		})
		logf("[slack-commands] starting Slack Socket Mode listener for %q", sc.Command.Name)
		_ = l.RunEventLoopContext(ctx)
		if ctx.Err() != nil {
			return nil
		}
		logf("[slack-commands] Socket Mode listener disconnected; retrying with backoff")
	}
}

// ephemeralResponder posts a private message visible only to the invoking
// user via chat.postEphemeral.
func ephemeralResponder(client *socketmode.Client) Responder {
	return func(ctx context.Context, channelID, userID, text string) error {
		if client == nil {
			return errors.New("slack client unavailable")
		}
		_, err := client.PostEphemeralContext(ctx, channelID, userID, slack.MsgOptionText(text, false))
		return stripTokenFromError(err)
	}
}

// responseURLResponder posts a private (ephemeral) response through the
// command's temporary response URL. The URL itself is a short-lived
// credential and is never logged.
func responseURLResponder(responseURL string) Responder {
	client := &http.Client{
		Timeout:       8 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context, _, _ string, text string) error {
		endpoint, err := url.Parse(responseURL)
		if err != nil || endpoint.Scheme != "https" || endpoint.User != nil ||
			(endpoint.Host != "hooks.slack.com" && endpoint.Host != "hooks.slack-gov.com") {
			return errors.New("invalid Slack response endpoint")
		}
		payload := map[string]string{
			"response_type": "ephemeral",
			"text":          text,
		}
		return postJSON(ctx, client, endpoint.String(), payload)
	}
}

// stripTokenFromError defensively removes anything that looks like a Slack
// token (xox* or xapp-*) from an error string before it is logged.
func stripTokenFromError(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(stripTokens(err.Error()))
}

func stripTokens(msg string) string {
	for _, prefix := range []string{"xox", "xapp-"} {
		for {
			i := strings.Index(msg, prefix)
			if i < 0 {
				break
			}
			end := i + len(prefix)
			for end < len(msg) && msg[end] != ' ' && msg[end] != '"' && msg[end] != '\'' && msg[end] != '\n' && msg[end] != '\r' && msg[end] != '\t' {
				end++
			}
			msg = msg[:i] + "[redacted]" + msg[end:]
		}
	}
	return msg
}
