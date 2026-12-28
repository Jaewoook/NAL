package models

import (
	"encoding/json"
	"testing"
	"time"
)

func TestAlertLevelConstants(t *testing.T) {
	if AlertLevelInfo != "INFO" {
		t.Errorf("expected INFO, got %s", AlertLevelInfo)
	}
	if AlertLevelWarning != "WARNING" {
		t.Errorf("expected WARNING, got %s", AlertLevelWarning)
	}
	if AlertLevelCritical != "CRITICAL" {
		t.Errorf("expected CRITICAL, got %s", AlertLevelCritical)
	}
	if AlertLevelResolved != "RESOLVED" {
		t.Errorf("expected RESOLVED, got %s", AlertLevelResolved)
	}
}

func TestModelsJSONSerialization(t *testing.T) {
	now := time.Now().Truncate(time.Second)

	metrics := &SystemMetrics{
		Timestamp:          now,
		CPUPercent:         42.5,
		MemoryPercent:      68.2,
		DiskPercent:        55.0,
		DiskMountPoint:     "/",
		DiskUsedBytes:      550 * 1024 * 1024 * 1024,
		DiskTotalBytes:     1000 * 1024 * 1024 * 1024,
		DiskAvailableBytes: 450 * 1024 * 1024 * 1024,
		Disks: []DiskUsage{
			{
				MountPoint:     "/",
				Device:         "/dev/disk3s1s1",
				Fstype:         "apfs",
				TotalBytes:     1000 * 1024 * 1024 * 1024,
				UsedBytes:      550 * 1024 * 1024 * 1024,
				AvailableBytes: 450 * 1024 * 1024 * 1024,
				UsedPercent:    55.0,
			},
		},
		Load1:         1.2,
		Load5:         1.5,
		Load15:        1.1,
		UptimeSeconds: 86400,
		TopProcesses: []ProcessInfo{
			{
				PID:           1234,
				Name:          "stress",
				CPUPercent:    40.0,
				MemoryPercent: 2.5,
			},
		},
	}

	data, err := json.Marshal(metrics)
	if err != nil {
		t.Fatalf("failed to marshal SystemMetrics: %v", err)
	}

	var decoded SystemMetrics
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("failed to unmarshal SystemMetrics: %v", err)
	}

	if decoded.CPUPercent != 42.5 {
		t.Errorf("expected 42.5 CPUPercent, got %f", decoded.CPUPercent)
	}
	if decoded.DiskMountPoint != "/" || decoded.DiskTotalBytes != metrics.DiskTotalBytes ||
		decoded.DiskUsedBytes != metrics.DiskUsedBytes || decoded.DiskAvailableBytes != metrics.DiskAvailableBytes {
		t.Errorf("unexpected primary disk capacity fields: %+v", decoded)
	}
	if len(decoded.Disks) != 1 || decoded.Disks[0].MountPoint != "/" || decoded.Disks[0].AvailableBytes != metrics.DiskAvailableBytes {
		t.Errorf("unexpected disks slice: %+v", decoded.Disks)
	}
	if len(decoded.TopProcesses) != 1 || decoded.TopProcesses[0].Name != "stress" {
		t.Errorf("unexpected top processes: %v", decoded.TopProcesses)
	}

	event := &RawConditionEvent{
		RuleName:       "cpu_spike",
		IsActive:       true,
		Level:          AlertLevelCritical,
		CurrentValue:   95.0,
		ThresholdValue: 85.0,
		Message:        "CPU Spike at 95%",
		TopProcesses:   metrics.TopProcesses,
	}

	eventData, err := json.Marshal(event)
	if err != nil {
		t.Fatalf("failed to marshal RawConditionEvent: %v", err)
	}

	var decodedEvent RawConditionEvent
	if err := json.Unmarshal(eventData, &decodedEvent); err != nil {
		t.Fatalf("failed to unmarshal RawConditionEvent: %v", err)
	}
	if decodedEvent.RuleName != "cpu_spike" || !decodedEvent.IsActive || decodedEvent.Level != AlertLevelCritical {
		t.Errorf("unexpected decoded event: %v", decodedEvent)
	}

	alert := &Alert{
		Title:          "CPU Alert",
		Message:        "CPU high",
		Level:          AlertLevelCritical,
		MetricName:     "CPU",
		CurrentValue:   95.0,
		ThresholdValue: 85.0,
		Timestamp:      now,
		Hostname:       "server1",
		TopProcesses:   metrics.TopProcesses,
	}

	alertData, err := json.Marshal(alert)
	if err != nil {
		t.Fatalf("failed to marshal Alert: %v", err)
	}

	var decodedAlert Alert
	if err := json.Unmarshal(alertData, &decodedAlert); err != nil {
		t.Fatalf("failed to unmarshal Alert: %v", err)
	}
	if decodedAlert.Title != "CPU Alert" || decodedAlert.Level != AlertLevelCritical {
		t.Errorf("unexpected decoded alert: %v", decodedAlert)
	}
}

func TestFormatBytes(t *testing.T) {
	tests := []struct {
		bytes uint64
		want  string
	}{
		{0, "0 B"},
		{512, "512 B"},
		{1024, "1.0 KiB"},
		{1536, "1.5 KiB"},
		{10 * 1024 * 1024 * 1024, "10.0 GiB"},
		{2 * 1024 * 1024 * 1024 * 1024, "2.0 TiB"},
	}
	for _, tc := range tests {
		if got := FormatBytes(tc.bytes); got != tc.want {
			t.Errorf("FormatBytes(%d) = %q, want %q", tc.bytes, got, tc.want)
		}
	}
}

func TestPrimaryDiskIndex(t *testing.T) {
	disks := []DiskUsage{
		{MountPoint: "/", TotalBytes: 100},
		{MountPoint: "/volume2", TotalBytes: 8000},
	}
	if idx := PrimaryDiskIndex(disks, "/volume2", 8000); idx != 1 {
		t.Errorf("exact match = %d, want 1", idx)
	}
	if idx := PrimaryDiskIndex(disks, "/volume2/docker", 8000); idx != 1 {
		t.Errorf("ancestor match = %d, want 1", idx)
	}
	if idx := PrimaryDiskIndex(disks, "/volume2/docker", 9999); idx != -1 {
		t.Errorf("mismatched total = %d, want -1", idx)
	}
	// Deepest ancestor (/volume2, 8000) differs from 100 -> must NOT jump over /volume2 to match / (100).
	if idx := PrimaryDiskIndex(disks, "/volume2/separate", 100); idx != -1 {
		t.Errorf("should not skip closer ancestor mount = %d, want -1", idx)
	}
	if idx := PrimaryDiskIndex(disks, "", 8000); idx != -1 {
		t.Errorf("empty mount = %d, want -1", idx)
	}
}
