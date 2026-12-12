//go:build darwin

package collector

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
	"time"

	"github.com/jaewoook/server-monitor/internal/models"
)

const (
	// gpuSampleTimeout bounds the fixed `ioreg` invocation used to read the
	// Apple Silicon accelerator statistics.
	gpuSampleTimeout = 3 * time.Second

	// maxGPUOutputBytes bounds the ioreg output we are willing to parse.
	maxGPUOutputBytes = 1 << 20
)

// darwinGPUReader abstracts the fixed, read-only `ioreg -r -d 1 -w 0 -c
// IOAccelerator` command so tests can inject canned output. The arguments are
// hard-coded; nothing user-controlled is ever passed to the process.
type darwinGPUReader func(ctx context.Context) ([]byte, error)

var defaultDarwinGPUReader darwinGPUReader = func(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gpuSampleTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-r", "-d", "1", "-w", "0", "-c", "IOAccelerator")
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = nil
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	if out.Len() > maxGPUOutputBytes {
		return nil, context.DeadlineExceeded
	}
	return out.Bytes(), nil
}

// collectGPUUtilization samples the Apple Silicon GPU's "Device Utilization %"
// from the IORegistry PerformanceStatistics dictionary. It requires no root
// privileges. When the accelerator exposes no statistics (Intel Mac, missing
// key, unreadable output) the reading stays explicitly unavailable instead of
// being reported as 0%.
func (c *Collector) collectGPUUtilization(ctx context.Context, metrics *models.SystemMetrics) {
	util, err := readDarwinGPUUtilization(ctx, defaultDarwinGPUReader)
	if err != nil {
		metrics.GPUFailed = true
		return
	}
	if util >= 0 {
		metrics.GPUPercent = util
		metrics.HasGPUUtil = true
	}
}

// readDarwinGPUUtilization runs the fixed ioreg reader and parses the first
// accelerator PerformanceStatistics dictionary. It returns:
//   - (percent, nil) when a valid 0-100 utilization reading is present;
//   - (-1, nil) when the output is well-formed but carries no usable reading
//     (unavailable telemetry, not an error);
//   - (0, err) when the command or output itself failed.
func readDarwinGPUUtilization(ctx context.Context, read darwinGPUReader) (float64, error) {
	if read == nil {
		read = defaultDarwinGPUReader
	}
	out, err := read(ctx)
	if err != nil {
		return 0, err
	}
	stats := parseIOAccelPerformanceStats(out)
	if stats == nil {
		return -1, nil
	}
	raw, ok := stats["Device Utilization %"]
	if !ok {
		return -1, nil
	}
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil || val < 0 || val > 100 {
		return -1, nil
	}
	return val, nil
}

// parseIOAccelPerformanceStats extracts the top-level key/value pairs of the
// first `"PerformanceStatistics" = {...}` dictionary found in ioreg output.
// Values are returned as raw trimmed text; nested dictionaries/arrays are kept
// as text so unknown keys never derail parsing. Returns nil when no dictionary
// is present.
func parseIOAccelPerformanceStats(out []byte) map[string]string {
	marker := []byte(`"PerformanceStatistics"`)
	idx := bytes.Index(out, marker)
	if idx < 0 {
		return nil
	}
	rest := out[idx+len(marker):]
	open := bytes.IndexByte(rest, '{')
	if open < 0 {
		return nil
	}
	// Only "=" may sit between the key and the opening brace.
	if between := bytes.TrimSpace(rest[:open]); string(between) != "=" {
		return nil
	}
	return parseFlatIORegDict(rest[open+1:])
}

// parseFlatIORegDict parses pairs until the closing brace of the dictionary.
// Keys are whole quoted strings; commas inside nested braces/parens or quotes
// do not split pairs.
func parseFlatIORegDict(body []byte) map[string]string {
	pairs := map[string]string{}
	depth, inQuote, start := 0, false, 0

	flush := func(end int) {
		pair := bytes.TrimSpace(body[start:end])
		sep := bytes.Index(pair, []byte("="))
		if sep <= 0 {
			return
		}
		key, err := strconv.Unquote(string(bytes.TrimSpace(pair[:sep])))
		if err != nil {
			return
		}
		pairs[key] = string(bytes.TrimSpace(pair[sep+1:]))
	}

	for i := 0; i < len(body); i++ {
		switch ch := body[i]; {
		case ch == '"':
			inQuote = !inQuote
		case inQuote:
		case ch == '{' || ch == '(':
			depth++
		case ch == '}' || ch == ')':
			if depth > 0 {
				depth--
				continue
			}
			flush(i)
			return pairs
		case ch == ',' && depth == 0:
			flush(i)
			start = i + 1
		}
	}
	// Unterminated dictionary: treat as no usable statistics.
	return nil
}
