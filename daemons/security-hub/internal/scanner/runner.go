package scanner

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
)

type CommandRunner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

type inputCommandRunner interface {
	RunInput(ctx context.Context, input io.Reader, name string, args ...string) ([]byte, error)
}

// StreamingCommandRunner is an optional extension of CommandRunner that emits stdout/stderr
// lines in real time while still returning the combined output bytes on completion.
type StreamingCommandRunner interface {
	RunStreaming(ctx context.Context, onLine func(stream, line string), name string, args ...string) ([]byte, error)
}

type OSCommandRunner struct{}

func NewOSCommandRunner() *OSCommandRunner {
	return &OSCommandRunner{}
}

type commandEnvContextKey struct{}

// WithCommandEnv returns a derived context carrying additional KEY=VALUE environment
// overrides applied when OSCommandRunner executes commands.
func WithCommandEnv(ctx context.Context, env map[string]string) context.Context {
	if len(env) == 0 {
		return ctx
	}
	merged := CommandEnvFromContext(ctx)
	if merged == nil {
		merged = make(map[string]string, len(env))
	}
	for k, v := range env {
		if strings.TrimSpace(k) == "" {
			continue
		}
		merged[k] = v
	}
	return context.WithValue(ctx, commandEnvContextKey{}, merged)
}

// CommandEnvFromContext returns a copy of extra command environment overrides attached to ctx.
func CommandEnvFromContext(ctx context.Context) map[string]string {
	if ctx == nil {
		return nil
	}
	raw, ok := ctx.Value(commandEnvContextKey{}).(map[string]string)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		out[k] = v
	}
	return out
}

func commandEnv(ctx context.Context) []string {
	// os/exec uses the last value for each key.
	env := append(os.Environ(), "PATH=/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", "DEBIAN_FRONTEND=noninteractive", "LC_MESSAGES=C")
	for k, v := range CommandEnvFromContext(ctx) {
		env = append(env, k+"="+v)
	}
	return env
}

func (r *OSCommandRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	return r.RunInput(ctx, nil, name, args...)
}

func (r *OSCommandRunner) RunInput(ctx context.Context, input io.Reader, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = commandEnv(ctx)
	cmd.Stdin = input
	return cmd.CombinedOutput()
}

// OutputCommandRunner streams stdout without mixing stderr into binary or JSON output.
type OutputCommandRunner interface {
	RunOutput(ctx context.Context, dst io.Writer, name string, args ...string) error
}

// Retain only the end of stderr. Compose diagnostics may contain environment
// values or file contents, so only known error categories can enter task logs.
type diagnosticTail []byte

func (tail *diagnosticTail) Write(p []byte) (int, error) {
	const limit = 4096
	n := len(p)
	if n >= limit {
		*tail = append((*tail)[:0], p[n-limit:]...)
	} else {
		if excess := len(*tail) + n - limit; excess > 0 {
			*tail = (*tail)[excess:]
		}
		*tail = append(*tail, p...)
	}
	return n, nil
}

func (tail diagnosticTail) reason() string {
	msg := strings.ToLower(string(tail))
	for _, reason := range []string{"pull access denied", "permission denied", "no space left on device", "required variable", "cannot connect to the docker daemon", "no such file or directory", "no such volume", "manifest unknown", "connection refused", "i/o timeout", "no such host"} {
		if strings.Contains(msg, reason) {
			return reason
		}
	}
	if strings.Contains(msg, "yaml:") || strings.Contains(msg, "invalid yaml") {
		return "invalid YAML"
	}
	return ""
}

func (r *OSCommandRunner) RunOutput(ctx context.Context, dst io.Writer, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = commandEnv(ctx)
	cmd.Stdout = dst
	var diagnostics diagnosticTail
	cmd.Stderr = &diagnostics
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if reason := diagnostics.reason(); reason != "" {
			return fmt.Errorf("%w: %s", err, reason)
		}
	}
	return err
}

func (r *OSCommandRunner) RunStreaming(ctx context.Context, onLine func(stream, line string), name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = commandEnv(ctx)

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	var bufMu sync.Mutex
	var combined bytes.Buffer
	var wg sync.WaitGroup

	readStream := func(r io.Reader, streamName string) {
		defer wg.Done()
		sc := bufio.NewScanner(r)
		sc.Buffer(make([]byte, 64*1024), 512*1024)
		for sc.Scan() {
			line := strings.TrimRight(sc.Text(), "\r")
			bufMu.Lock()
			combined.WriteString(line)
			combined.WriteByte('\n')
			bufMu.Unlock()
			if onLine != nil && strings.TrimSpace(line) != "" {
				onLine(streamName, line)
			}
		}
	}

	wg.Add(2)
	go readStream(stdoutPipe, "stdout")
	go readStream(stderrPipe, "stderr")

	wg.Wait()
	waitErr := cmd.Wait()
	return combined.Bytes(), waitErr
}
