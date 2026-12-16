//go:build darwin

package collector

import (
	"bytes"
	"context"
	"errors"
	"math"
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

var errGPUOutputTooLarge = errors.New("ioreg output exceeded maximum size")

type limitedBuffer struct {
	buf      bytes.Buffer
	limit    int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		b.exceeded = true
		return 0, errGPUOutputTooLarge
	}
	return b.buf.Write(p)
}

// darwinGPUReader abstracts the fixed, read-only `ioreg -r -d 1 -w 0 -c
// IOAccelerator` command so tests can inject canned output. The arguments are
// hard-coded; nothing user-controlled is ever passed to the process.
type darwinGPUReader func(ctx context.Context) ([]byte, error)

var defaultDarwinGPUReader darwinGPUReader = func(ctx context.Context) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, gpuSampleTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-r", "-d", "1", "-w", "0", "-c", "IOAccelerator")
	out := &limitedBuffer{limit: maxGPUOutputBytes}
	cmd.Stdout = out
	cmd.Stderr = nil
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if out.exceeded {
			return nil, errGPUOutputTooLarge
		}
		return nil, err
	}
	return out.buf.Bytes(), nil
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

// readDarwinGPUUtilization runs the fixed ioreg reader and scans accelerator
// PerformanceStatistics dictionaries for a valid "Device Utilization %" reading.
// It returns:
//   - (percent, nil) when a valid finite 0-100 utilization reading is present;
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
	for _, stats := range parseAllIOAccelPerformanceStats(out) {
		raw, ok := stats["Device Utilization %"]
		if !ok {
			continue
		}
		val, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 || val > 100 {
			continue
		}
		return val, nil
	}
	return -1, nil
}

// parseIOAccelPerformanceStats extracts the top-level key/value pairs of the
// first `"PerformanceStatistics" = {...}` dictionary found in ioreg output.
// Values are returned as raw trimmed text; nested dictionaries/arrays are kept
// as text so unknown keys never derail parsing. Returns nil when no dictionary
// is present.
func parseIOAccelPerformanceStats(out []byte) map[string]string {
	all := parseAllIOAccelPerformanceStats(out)
	if len(all) == 0 {
		return nil
	}
	return all[0]
}

// parseAllIOAccelPerformanceStats extracts all valid `"PerformanceStatistics" = {...}`
// dictionaries found in ioreg output in order.
func parseAllIOAccelPerformanceStats(out []byte) []map[string]string {
	marker := []byte(`"PerformanceStatistics"`)
	var results []map[string]string
	rest := out
	for len(rest) > 0 {
		idx := bytes.Index(rest, marker)
		if idx < 0 {
			break
		}
		after := rest[idx+len(marker):]
		open := bytes.IndexByte(after, '{')
		if open < 0 {
			break
		}
		// Only "=" may sit between the key and the opening brace.
		if between := bytes.TrimSpace(after[:open]); string(between) != "=" {
			rest = after
			continue
		}
		pairs, consumed := parseFlatIORegDict(after[open+1:])
		if pairs != nil {
			results = append(results, pairs)
		}
		rest = after[open+1+consumed:]
	}
	return results
}

// parseFlatIORegDict parses pairs until the closing brace of the dictionary.
// Keys are whole quoted strings; commas inside nested braces/parens or quotes
// (including escaped quotes) do not split pairs.
func parseFlatIORegDict(body []byte) (map[string]string, int) {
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
		ch := body[i]
		if inQuote {
			if ch == '\\' && i+1 < len(body) {
				i++
				continue
			}
			if ch == '"' {
				inQuote = false
			}
			continue
		}
		switch ch {
		case '"':
			inQuote = true
		case '{', '(':
			depth++
		case '}', ')':
			if depth > 0 {
				depth--
				continue
			}
			flush(i)
			return pairs, i + 1
		case ',':
			if depth == 0 {
				flush(i)
				start = i + 1
			}
		}
	}
	// Unterminated dictionary: treat as no usable statistics.
	return nil, len(body)
}
