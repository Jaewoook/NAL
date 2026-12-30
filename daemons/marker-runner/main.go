// Atlas initiates every connection. Axis can select a mode, never a command or path.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type capabilities struct {
	Version string
	Modes   []string
}

// Atlas uses Apple Silicon. In the Indra pipeline auto selects fast on MPS.
// Older fast pipelines can still call the VLM on scans and equations.
func (c capabilities) needsSurya(mode string) bool {
	switch mode {
	case "no_ocr", "indra":
		return false
	case "fast", "auto":
		return !slices.Contains(c.Modes, "indra")
	default:
		return true
	}
}

type job struct {
	LeaseSeconds     int    `json:"lease_seconds"`
	HeartbeatSeconds int    `json:"heartbeat_seconds"`
	TimeoutSeconds   int    `json:"timeout_seconds"`
	ID               string `json:"id"`
	Lease            string `json:"lease"`
	Mode             string `json:"mode"`
	MaxBytes         int64  `json:"max_bytes"`
	MaxPages         int    `json:"max_pages"`
}

var identifier = regexp.MustCompile("^[a-zA-Z0-9_-]{32}$")
var errRevoked = errors.New("assignment revoked")

type runner struct {
	capabilities
	client                      *http.Client
	axis, token, python, helper string
	model                       *surya
}

func (r *runner) request(ctx context.Context, method, action string, j *job, body io.Reader, failure string) (*http.Response, error) {
	path := "/runner/"
	if j != nil {
		path += j.ID + "/"
	}
	req, err := http.NewRequestWithContext(ctx, method, r.axis+path+action, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+r.token)
	if action == "claim" || action == "heartbeat" {
		req.Header.Set("X-Marker-Version", r.Version)
		req.Header.Set("X-Marker-Modes", strings.Join(r.Modes, ","))
	}
	if j != nil {
		req.Header.Set("X-Job-Lease", j.Lease)
	}
	if failure != "" {
		req.Header.Set("X-Job-Error", failure)
	}
	if file, ok := body.(*os.File); ok {
		info, err := file.Stat()
		if err != nil {
			return nil, err
		}
		req.ContentLength = info.Size()
		req.Header.Set("Content-Type", "application/zip")
	}
	return r.client.Do(req)
}

func (r *runner) claim(ctx context.Context) (*job, error) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	res, err := r.request(ctx, "POST", "claim", nil, nil, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("poll returned %s", res.Status)
	}
	var j job
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&j); err != nil {
		return nil, err
	}
	if !identifier.MatchString(j.ID) || !identifier.MatchString(j.Lease) || j.MaxBytes <= 0 || j.MaxPages <= 0 ||
		j.LeaseSeconds <= 0 || j.HeartbeatSeconds <= 0 || j.HeartbeatSeconds*2 >= j.LeaseSeconds ||
		j.TimeoutSeconds <= 0 || j.Mode == "" {
		return nil, errors.New("invalid job assignment")
	}
	return &j, nil
}

func (r *runner) notify(ctx context.Context, j *job, action, failure string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	res, err := r.request(ctx, "POST", action, j, nil, failure)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict || res.StatusCode == http.StatusNotFound {
		return errRevoked
	}
	if res.StatusCode != http.StatusNoContent {
		return fmt.Errorf("%s returned %s", action, res.Status)
	}
	return nil
}

func (r *runner) download(ctx context.Context, j *job, dir string) error {
	res, err := r.request(ctx, "GET", "pdf", j, nil, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > j.MaxBytes {
		return errors.New("invalid PDF response")
	}
	file, err := os.Create(filepath.Join(dir, "document.pdf"))
	if err != nil {
		return err
	}
	size, err := io.Copy(file, io.LimitReader(res.Body, j.MaxBytes+1))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if size < 1 || size > j.MaxBytes {
		return errors.New("invalid PDF size")
	}
	return closeErr
}

func (r *runner) command(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, r.python, append([]string{r.helper}, args...)...)
	cmd.Dir = dir
	// The runner credential is read from a local file and never passed to Marker.
	cmd.Env = append(os.Environ(), "MARKER_CLI="+filepath.Join(filepath.Dir(r.python), "marker_single"),
		"SURYA_INFERENCE_AUTOSTART=false", "SURYA_INFERENCE_BACKEND=mlx",
		"SURYA_INFERENCE_URL=http://127.0.0.1:8768/v1", "SURYA_GUIDED_LAYOUT=false", "DISABLE_TQDM=true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

func (r *runner) discover(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	output, err := r.command(ctx, "", "capabilities").Output()
	if err != nil {
		return fmt.Errorf("inspect marker_single --help: %w", err)
	}
	if err := json.Unmarshal(output, &r.capabilities); err != nil || r.Version == "" || len(r.Modes) == 0 {
		return errors.New("invalid Marker capabilities")
	}
	log.Printf("Marker %s supports %s", r.Version, strings.Join(r.Modes, ", "))
	return nil
}

func (r *runner) convert(ctx context.Context, j *job, dir string) string {
	if !slices.Contains(r.Modes, j.Mode) {
		return "unsupported"
	}
	if err := r.download(ctx, j, dir); err != nil {
		return "transfer"
	}
	mode := j.Mode
	if err := r.command(ctx, dir, "check", mode, strconv.Itoa(j.MaxPages)).Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 10 {
			return "invalid"
		}
		return "conversion"
	}
	if r.needsSurya(mode) {
		if err := r.model.acquire(ctx); err != nil {
			return "surya"
		}
		defer r.model.release()
	}
	if err := r.command(ctx, dir, "convert", mode).Run(); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 12 {
			return "output"
		}
		return "conversion"
	}
	file, err := os.Open(filepath.Join(dir, "result.zip"))
	if err != nil {
		return "output"
	}
	defer file.Close()
	res, err := r.request(ctx, "PUT", "result", j, file, "")
	if err != nil {
		return "transfer"
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 204:
		return ""
	case 507:
		return "storage"
	case 413, 422:
		return "output"
	default:
		return "transfer"
	}
}

// A transient network failure does not revoke a lease. Count from the
// request start so that response latency cannot extend our local deadline.
func (r *runner) heartbeat(ctx context.Context, cancel context.CancelFunc, j *job, interval, lease time.Duration) {
	deadline := time.Now().Add(lease)
	delay := interval
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(delay, time.Until(deadline))):
		}
		started := time.Now()
		if !started.Before(deadline) {
			cancel()
			return
		}
		attempt, stop := context.WithDeadline(ctx, deadline)
		err := r.notify(attempt, j, "heartbeat", "")
		stop()
		if errors.Is(err, errRevoked) {
			cancel()
			return
		}
		if err != nil {
			delay = min(interval/2, 5*time.Second)
			continue
		}
		deadline = started.Add(lease)
		delay = interval
	}
}

func (r *runner) handle(ctx context.Context, j *job) {
	dir, err := os.MkdirTemp("", "nal-marker-*")
	if err != nil {
		if err := r.notify(ctx, j, "fail", "transfer"); err != nil {
			log.Print(err)
		}
		return
	}
	defer os.RemoveAll(dir)
	work, cancel := context.WithTimeout(ctx, time.Duration(j.TimeoutSeconds)*time.Second)
	defer cancel()
	go r.heartbeat(work, cancel, j, time.Duration(j.HeartbeatSeconds)*time.Second, time.Duration(j.LeaseSeconds)*time.Second)
	failure := r.convert(work, j, dir)
	if failure != "" && ctx.Err() == nil {
		if err := r.notify(ctx, j, "fail", failure); err != nil {
			log.Printf("report failure: %v", err)
		}
	}
}

func (r *runner) poll(ctx context.Context) {
	for ctx.Err() == nil {
		j, err := r.claim(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("claim failed: %v", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
		} else if j != nil {
			r.handle(ctx, j)
		}
	}
}

func number(name string, fallback int) int {
	value, ok := os.LookupEnv(name)
	if !ok {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 {
		log.Fatalf("Invalid %s", name)
	}
	return n
}

func main() {
	axis := strings.TrimRight(os.Getenv("MARKER_AXIS_URL"), "/")
	u, err := url.Parse(axis)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		log.Fatal("MARKER_AXIS_URL must be a private HTTPS base URL")
	}
	path := os.Getenv("MARKER_TOKEN_FILE")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
		log.Fatal("Protect MARKER_TOKEN_FILE with mode 0600")
	}
	raw, err := os.ReadFile(path)
	token := strings.TrimSpace(string(raw))
	if err != nil || len(token) < 32 {
		log.Fatal("Missing runner token")
	}
	python := os.Getenv("MARKER_PYTHON")
	if !filepath.IsAbs(python) {
		log.Fatal("Set MARKER_PYTHON to the absolute Python path in the Marker environment")
	}
	executable, err := os.Executable()
	if err != nil {
		log.Fatal(err)
	}
	dir := filepath.Dir(executable)
	model := &surya{url: "http://127.0.0.1:8768/health", script: filepath.Join(dir, "surya.sh"), idle: time.Duration(number("SURYA_IDLE_TIMEOUT_SECONDS", 300)) * time.Second}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 6 * time.Minute,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r := &runner{client: client, axis: axis, token: token, python: python, helper: filepath.Join(dir, "task.py"), model: model}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	model.cleanup = func(ctx context.Context) error {
		return r.command(ctx, "", "cleanup").Run()
	}
	model.reconcile()
	if err := r.discover(ctx); err != nil {
		log.Fatal(err)
	}
	defer model.shutdown()
	workers := number("MARKER_MAX_CONCURRENT", 2)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() { defer group.Done(); r.poll(ctx) }()
	}
	group.Wait()
}
