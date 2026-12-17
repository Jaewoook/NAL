package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jaewoook/security-hub/internal/auth"
	"github.com/jaewoook/security-hub/internal/models"
)

func (s *Server) handleTasksList(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		auth.WriteJSONError(w, http.StatusInternalServerError, "store is not configured")
		return
	}
	filter := r.URL.Query().Get("type")
	tasks, err := s.store.ListTasks(r.Context(), filter, 50)
	if err != nil {
		auth.WriteJSONError(w, http.StatusInternalServerError, "failed to list tasks")
		return
	}
	writeJSON(w, http.StatusOK, tasks)
}

func (s *Server) handleTaskDetailOrStream(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		auth.WriteJSONError(w, http.StatusInternalServerError, "store is not configured")
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/tasks/")
	parts := strings.Split(trimmed, "/")
	taskID := parts[0]
	if taskID == "" || taskID == "." || taskID == ".." || strings.ContainsAny(taskID, `/\`) {
		auth.WriteJSONError(w, http.StatusNotFound, "task not found")
		return
	}

	if len(parts) == 2 && parts[1] == "download" {
		logPath := s.store.GetRawLogPath(taskID)
		raw, err := os.ReadFile(logPath)
		if err != nil {
			auth.WriteJSONError(w, http.StatusNotFound, "Log file not found")
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", taskID+".log"))
		_, _ = w.Write(raw)
		return
	}

	if len(parts) == 2 && parts[1] == "stream" {
		s.streamTaskLogsSSE(w, r, taskID)
		return
	}

	task, logs, err := s.store.GetTaskWithLogs(r.Context(), taskID)
	if err != nil {
		auth.WriteJSONError(w, http.StatusNotFound, "task not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task": task,
		"logs": logs,
	})
}

func parseAfterSeq(r *http.Request) int {
	for _, raw := range []string{r.URL.Query().Get("after_seq"), r.Header.Get("Last-Event-ID")} {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if seq, err := strconv.Atoi(raw); err == nil && seq > 0 {
			return seq
		}
	}
	return 0
}

func writeSSELogLine(w http.ResponseWriter, line models.TaskLogLine) {
	raw, _ := json.Marshal(line)
	if line.Seq > 0 {
		_, _ = fmt.Fprintf(w, "id: %d\ndata: %s\n\n", line.Seq, string(raw))
		return
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", string(raw))
}

func (s *Server) streamTaskLogsSSE(w http.ResponseWriter, r *http.Request, taskID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		auth.WriteJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	if _, _, err := s.store.GetTaskWithLogs(r.Context(), taskID); err != nil {
		auth.WriteJSONError(w, http.StatusNotFound, "task not found")
		return
	}

	ch, unsub := s.store.SubscribeTaskLogs(taskID)
	defer unsub()

	task, existingLogs, err := s.store.GetTaskWithLogs(r.Context(), taskID)
	if err != nil {
		auth.WriteJSONError(w, http.StatusNotFound, "task not found")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	lastSentSeq := parseAfterSeq(r)
	send := func(line models.TaskLogLine) {
		if line.Seq > 0 && line.Seq <= lastSentSeq {
			return
		}
		writeSSELogLine(w, line)
		if line.Seq > lastSentSeq {
			lastSentSeq = line.Seq
		}
	}
	for _, line := range existingLogs {
		send(line)
	}
	flusher.Flush()

	if task.Status != "running" {
		_, _ = fmt.Fprintf(w, "event: done\ndata: %q\n\n", task.Status)
		flusher.Flush()
		return
	}

	shutCh := s.shutdownChan()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-shutCh:
			return
		case <-keepalive.C:
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case line, ok := <-ch:
			// A full subscriber channel drops messages. Replay from the store
			// before advancing past a gap, and drain the tail at completion.
			if !ok || (line.Seq > lastSentSeq && line.Seq-lastSentSeq > 1) {
				curTask, logs, err := s.store.GetTaskWithLogs(r.Context(), taskID)
				if err != nil || curTask == nil {
					if !ok {
						// FinishTask closed the subscription. Refresh the dashboard
						// without inventing a successful final status.
						_, _ = fmt.Fprint(w, "event: done\ndata: \"unknown\"\n\n")
						flusher.Flush()
					}
					return
				}
				for _, pending := range logs {
					send(pending)
				}
				if !ok {
					_, _ = fmt.Fprintf(w, "event: done\ndata: %q\n\n", curTask.Status)
					flusher.Flush()
					return
				}
			}

			send(line)
			flusher.Flush()
		}
	}
}
