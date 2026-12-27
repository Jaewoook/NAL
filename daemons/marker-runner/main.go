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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type job struct {
	ID       string `json:"id"`
	Lease    string `json:"lease"`
	Mode     string `json:"mode"`
	MaxBytes int64  `json:"max_bytes"`
	MaxPages int    `json:"max_pages"`
}

var identifier = regexp.MustCompile("^[a-zA-Z0-9_-]{32}$")
var markerModes = map[string]string{"fast": "fast", "balanced": "balanced", "auto": "balanced", "quality": "vllm"}

type runner struct {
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
	if !identifier.MatchString(j.ID) || !identifier.MatchString(j.Lease) || j.MaxBytes <= 0 || j.MaxPages <= 0 || markerModes[j.Mode] == "" {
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

func (r *runner) execute(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, r.python, append([]string{r.helper}, args...)...)
	cmd.Dir = dir
	// The runner credential is read from a local file and never passed to Marker.
	cmd.Env = append(os.Environ(), "MARKER_CLI="+filepath.Join(filepath.Dir(r.python), "marker_single"),
		"SURYA_INFERENCE_AUTOSTART=false", "SURYA_INFERENCE_BACKEND=mlx",
		"SURYA_INFERENCE_URL=http://127.0.0.1:8768/v1", "SURYA_GUIDED_LAYOUT=false", "DISABLE_TQDM=true")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

func (r *runner) convert(ctx context.Context, j *job, dir string) string {
	if err := r.download(ctx, j, dir); err != nil {
		return "transfer"
	}
	mode := markerModes[j.Mode]
	if err := r.execute(ctx, dir, "check", mode, strconv.Itoa(j.MaxPages)); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			switch exit.ExitCode() {
			case 10:
				return "invalid"
			case 11:
				return "unsupported"
			}
		}
		return "conversion"
	}
	if mode != "fast" {
		if err := r.model.acquire(ctx); err != nil {
			return "surya"
		}
		defer r.model.release()
	}
	if err := r.execute(ctx, dir, "convert", mode); err != nil {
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
	case 413, 422:
		return "output"
	default:
		return "transfer"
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
	work, cancel := context.WithTimeout(ctx, 6*time.Hour)
	defer cancel()
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-tick.C:
				if err := r.notify(work, j, "heartbeat", ""); err != nil {
					cancel()
					return
				}
			}
		}
	}()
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
	defer model.shutdown()
	workers := number("MARKER_MAX_CONCURRENT", 2)
	var group sync.WaitGroup
	for range workers {
		group.Add(1)
		go func() { defer group.Done(); r.poll(ctx) }()
	}
	group.Wait()
}
