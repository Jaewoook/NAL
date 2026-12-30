package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRunnerTransfersAndCleansUp(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	j := job{LeaseSeconds: 120, HeartbeatSeconds: 30, TimeoutSeconds: 600, ID: strings.Repeat("a", 32), Lease: strings.Repeat("b", 32), Mode: "fast", MaxBytes: 16, MaxPages: 500}
	result := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing authentication")
		}
		if req.URL.Path == "/runner/claim" {
			if req.Header.Get("X-Marker-Modes") != "fast,indra" || req.Header.Get("X-Marker-Version") != "2.2.1" {
				t.Error("missing capabilities")
			}
			json.NewEncoder(w).Encode(j)
			return
		}
		if req.Header.Get("X-Job-Lease") != j.Lease {
			t.Error("missing lease")
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /runner/" + j.ID + "/pdf":
			io.WriteString(w, "%PDF-fixture")
			return
		case "PUT /runner/" + j.ID + "/result":
			body, _ := io.ReadAll(req.Body)
			result <- string(body)
		case "POST /runner/" + j.ID + "/fail":
			result <- req.Header.Get("X-Job-Error")
		default:
			t.Errorf("unexpected request %s", req.URL.Path)
			w.WriteHeader(400)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	helper := filepath.Join(temp, "fixture.sh")
	script := `set -eu
case "$1" in
    capabilities) echo '{"version":"2.2.1","modes":["fast","indra"]}' ;;
    check) test "$3" = 500 ;;
    convert) test "$2" = fast; cp document.pdf result.zip ;;
esac
`
	if err := os.WriteFile(helper, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	r := &runner{client: server.Client(), axis: server.URL, python: "/bin/sh", helper: helper, token: "fixture"}
	if err := r.discover(t.Context()); err != nil {
		t.Fatal(err)
	}
	claimed, err := r.claim(t.Context())
	if err != nil || claimed == nil || *claimed != j {
		t.Fatalf("claim %v %v", claimed, err)
	}
	r.handle(t.Context(), claimed)
	if got := <-result; got != "%PDF-fixture" {
		t.Fatalf("unexpected result %q", got)
	}
	claimed.MaxBytes = 1
	r.handle(t.Context(), claimed)
	if got := <-result; got != "transfer" {
		t.Fatalf("unexpected failure %q", got)
	}
	if files, err := os.ReadDir(temp); err != nil || len(files) != 1 {
		t.Fatalf("temporary files left: %v %v", files, err)
	}
}

func TestSharedModelIdleShutdown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		fmt.Fprint(w, `{"loaded_model":"fixture"}`)
	}))
	defer server.Close()
	script := filepath.Join(t.TempDir(), "service.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\necho \"$1\" >> \"$0.actions\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	s := &surya{url: server.URL, script: script, idle: 30 * time.Millisecond}
	defer s.shutdown()
	for range 2 {
		if err := s.acquire(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	s.release()
	if s.timer != nil {
		t.Fatal("scheduled shutdown while a user was active")
	}
	s.release()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		actions, _ := os.ReadFile(script + ".actions")
		if string(actions) == "runner-start\nrunner-stop\n" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected a single model startup and idle shutdown")
}

func TestNativeModes(t *testing.T) {
	legacy := capabilities{Modes: []string{"balanced", "fast"}}
	if !legacy.needsSurya("fast") {
		t.Fatal("legacy fast requires OCR")
	}
	c := capabilities{Modes: []string{"auto", "no_ocr", "fast", "balanced", "indra", "vllm", "surya", "accurate"}}
	for _, mode := range c.Modes {
		want := mode == "vllm" || mode == "balanced" || mode == "surya" || mode == "accurate"
		if c.needsSurya(mode) != want {
			t.Errorf("unexpected Surya usage for %s", mode)
		}
	}
	r := runner{capabilities: legacy}
	if r.convert(t.Context(), &job{Mode: "vllm"}, "") != "unsupported" {
		t.Fatal("unsupported mode accepted")
	}
}

func TestHeartbeatRecovery(t *testing.T) {
	responses := make(chan int, 3)
	for _, status := range []int{503, 204, 409} {
		responses <- status
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		select {
		case status := <-responses:
			w.WriteHeader(status)
		default:
			t.Error("retried revoked lease")
			w.WriteHeader(409)
		}
	}))
	defer server.Close()
	r := runner{client: server.Client(), axis: server.URL}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	r.heartbeat(ctx, cancel, &job{}, 10*time.Millisecond, time.Second)
	if ctx.Err() != context.Canceled || len(responses) != 0 {
		t.Fatal("lease cancelled before retry or ignored revocation")
	}
}

func TestLeaseExpiry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(503)
	}))
	defer server.Close()
	r := runner{client: server.Client(), axis: server.URL}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	start := time.Now()
	r.heartbeat(ctx, cancel, &job{}, 10*time.Millisecond, 80*time.Millisecond)
	if ctx.Err() != context.Canceled || time.Since(start) < 80*time.Millisecond {
		t.Fatal("wrong lease deadline")
	}
}

func TestReconcileOrphans(t *testing.T) {
	calls := 0
	s := &surya{script: "/usr/bin/true", cleanup: func(context.Context) error { calls++; return nil }}
	s.reconcile()
	if calls != 1 || s.running {
		t.Fatal("startup cleanup skipped")
	}
}
