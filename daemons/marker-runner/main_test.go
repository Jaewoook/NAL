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
	j := job{ID: strings.Repeat("a", 32), Lease: strings.Repeat("b", 32), Mode: "fast", MaxBytes: 16, MaxPages: 500}
	result := make(chan string, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("missing authentication")
		}
		if req.URL.Path == "/runner/claim" {
			json.NewEncoder(w).Encode(j)
			return
		}
		if req.Header.Get("X-Job-Lease") != j.Lease {
			t.Error("missing lease")
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /runner/" + j.ID + "/pdf":
			io.WriteString(w, "%PDF-fixture")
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
	script := "set -eu\ncase \"$1\" in\ncheck) test \"$3\" = 500 ;;\nconvert) test \"$2\" = fast; cp document.pdf result.zip ;;\nesac\n"
	if err := os.WriteFile(helper, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	r := &runner{client: server.Client(), axis: server.URL, python: "/bin/sh", helper: helper, token: "fixture"}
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
		if string(actions) == "start\nstop\n" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected a single model startup and idle shutdown")
}
