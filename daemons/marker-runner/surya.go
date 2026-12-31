package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os/exec"
	"sync"
	"time"
)

var suryaClient = func() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{Transport: transport}
}()

// One shared MLX process. Hold the lock through startup so only one bootstrap runs.
type surya struct {
	cleanup func(context.Context) error
	client  *http.Client
	mu      sync.Mutex
	users   int
	script  string
	url     string
	idle    time.Duration
	timer   *time.Timer
	running bool
}

// Recover only helpers and launchd jobs owned by this runner after a crash.
func (s *surya) reconcile() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = true
	s.stop()
}

func (s *surya) healthy(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", s.url, nil)
	client := s.client
	if client == nil {
		client = suryaClient
	}
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var status struct {
		Model string `json:"loaded_model"`
	}
	return response.StatusCode == 200 && json.NewDecoder(response.Body).Decode(&status) == nil && status.Model != ""
}

func (s *surya) acquire(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if !s.running || !s.healthy(ctx) {
		ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		s.running = true
		if err := exec.CommandContext(ctx, s.script, "runner-start").Run(); err != nil {
			s.scheduleStop()
			return err
		}
		for !s.healthy(ctx) {
			select {
			case <-ctx.Done():
				s.scheduleStop()
				return errors.New("Surya did not become ready")
			case <-time.After(time.Second):
			}
		}
	}
	s.users++
	return nil
}

func (s *surya) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.users--
	s.scheduleStop()
}

func (s *surya) scheduleStop() {
	if s.users != 0 || !s.running {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(s.idle, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.timer == timer && s.users == 0 {
			s.stop()
		}
	})
	s.timer = timer
}

func (s *surya) stop() {
	if s.timer != nil {
		s.timer.Stop()
		s.timer = nil
	}
	if !s.running {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, s.script, "runner-stop").Run()
	if s.cleanup != nil {
		err = errors.Join(err, s.cleanup(ctx))
	}
	if err != nil {
		log.Printf("Surya shutdown failed: %v", err)
		s.scheduleStop()
		return
	}
	s.running = false
}

func (s *surya) shutdown() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stop()
}
