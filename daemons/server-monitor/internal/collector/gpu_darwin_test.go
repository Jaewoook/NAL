//go:build darwin

package collector

import (
	"context"
	"errors"
	"testing"

	"github.com/jaewoook/server-monitor/internal/models"
)

const realIOAccelOutput = `+-o AppleH13GpuAccelerator  <class AGXAcceleratorG15, id 0x1000003e1, registered, matched, active, busy 0 (1234 ms), retain 42>
  {
    "IOClass" = "AGXAcceleratorG15"
    "PerformanceStatistics" = {"In use system memory (driver)"=0,"Alloc system memory"=943783936,"Tiler Utilization %"=12,"recoveryCount"=0,"lastRecoveryTime"=0,"Renderer Utilization %"=9,"TiledSceneBytes"=0,"Device Utilization %"=42,"SplitSceneCount"=0,"Allocated PB Size"=11927552,"In use system memory"=12550144}
  }
`

func TestReadDarwinGPUUtilization(t *testing.T) {
	tests := []struct {
		name    string
		out     string
		err     error
		want    float64
		wantErr bool
	}{
		{
			name: "real ioreg output",
			out:  realIOAccelOutput,
			want: 42,
		},
		{
			name: "zero utilization is a real reading",
			out:  `{"PerformanceStatistics" = {"Device Utilization %"=0,"recoveryCount"=0}}`,
			want: 0,
		},
		{
			name: "no performance statistics",
			out:  `+-o IOAccelerator <class IOAccelerator> { "IOClass" = "IOAccelerator" }`,
			want: -1,
		},
		{
			name: "missing utilization key",
			out:  `{"PerformanceStatistics" = {"Alloc system memory"=123}}`,
			want: -1,
		},
		{
			name: "non-numeric utilization",
			out:  `{"PerformanceStatistics" = {"Device Utilization %"="abc"}}`,
			want: -1,
		},
		{
			name: "out-of-range utilization",
			out:  `{"PerformanceStatistics" = {"Device Utilization %"=120}}`,
			want: -1,
		},
		{
			name: "NaN utilization rejected",
			out:  `{"PerformanceStatistics" = {"Device Utilization %"=NaN}}`,
			want: -1,
		},
		{
			name: "Inf utilization rejected",
			out:  `{"PerformanceStatistics" = {"Device Utilization %"=+Inf}}`,
			want: -1,
		},
		{
			name: "escaped quote before utilization key",
			out:  `{"PerformanceStatistics" = {"Label"="foo\"bar,baz","Device Utilization %"=27}}`,
			want: 27,
		},
		{
			name: "second accelerator provides utilization",
			out:  `{"PerformanceStatistics" = {"Alloc system memory"=123}} {"PerformanceStatistics" = {"Device Utilization %"=64}}`,
			want: 64,
		},
		{
			name:    "command failure",
			err:     errors.New("ioreg not found"),
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := readDarwinGPUUtilization(context.Background(), func(context.Context) ([]byte, error) {
				return []byte(tc.out), tc.err
			})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got value %v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestParseIOAccelPerformanceStats(t *testing.T) {
	stats := parseIOAccelPerformanceStats([]byte(realIOAccelOutput))
	if stats == nil {
		t.Fatal("expected statistics dictionary")
	}
	if got := stats["Device Utilization %"]; got != "42" {
		t.Errorf("Device Utilization %% = %q, want 42", got)
	}
	if got := stats["Alloc system memory"]; got != "943783936" {
		t.Errorf("Alloc system memory = %q", got)
	}
	// Whole-key matching: the "(driver)" variant must not answer for the plain key.
	if _, ok := stats["In use system memory"]; !ok {
		t.Error("expected exact key \"In use system memory\"")
	}
	if got := stats["In use system memory"]; got != "12550144" {
		t.Errorf("In use system memory = %q, want 12550144", got)
	}

	if parseIOAccelPerformanceStats([]byte("no stats here")) != nil {
		t.Error("expected nil for output without statistics")
	}
	if parseIOAccelPerformanceStats([]byte(`"PerformanceStatistics" = {unterminated`)) != nil {
		t.Error("expected nil for unterminated dictionary")
	}
}

func TestCollectGPUUtilizationUnavailableSemantics(t *testing.T) {
	c := New(0, "/")
	metrics := &models.SystemMetrics{}
	c.collectGPUUtilization(context.Background(), metrics)
	// On a real Mac with a live GPU the reading usually succeeds; either way,
	// a failed read must mark GPUFailed and never claim availability with a
	// fabricated value.
	if metrics.HasGPUUtil && metrics.GPUFailed {
		t.Error("GPU read cannot be both available and failed")
	}
	if metrics.HasGPUUtil && (metrics.GPUPercent < 0 || metrics.GPUPercent > 100) {
		t.Errorf("GPU percent out of range: %v", metrics.GPUPercent)
	}
}

func TestLimitedBufferEnforcesBound(t *testing.T) {
	b := &limitedBuffer{limit: 8}
	if _, err := b.Write([]byte("1234")); err != nil {
		t.Fatalf("unexpected write error: %v", err)
	}
	if _, err := b.Write([]byte("56789")); !errors.Is(err, errGPUOutputTooLarge) {
		t.Fatalf("expected errGPUOutputTooLarge, got %v", err)
	}
	if !b.exceeded {
		t.Error("expected exceeded=true")
	}
	if b.buf.Len() != 4 {
		t.Errorf("buffer length = %d, want 4", b.buf.Len())
	}
}
