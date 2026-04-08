package dashboard

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// promResult holds parsed Prometheus text-format metrics from a single scrape.
type promResult struct {
	metrics map[string]float64
}

func (r *promResult) get(suffix string) (float64, bool) {
	for k, v := range r.metrics {
		if strings.HasSuffix(k, suffix) || strings.Contains(k, suffix) {
			return v, true
		}
	}
	return 0, false
}

func (r *promResult) getLabeled(suffix string, labelPairs ...string) (float64, bool) {
	if len(labelPairs)%2 != 0 {
		return 0, false
	}
	for k, v := range r.metrics {
		if !strings.Contains(k, suffix) {
			continue
		}
		match := true
		for i := 0; i < len(labelPairs); i += 2 {
			needle := fmt.Sprintf(`%s="%s"`, labelPairs[i], labelPairs[i+1])
			if !strings.Contains(k, needle) {
				match = false
				break
			}
		}
		if match {
			return v, true
		}
	}
	return 0, false
}

// batcherPendingBlocksCount returns op-batcher's live pending_blocks_count{stage="added"}
// value, with the same fallback semantics as monitor.PromScrapeResult.BatcherPendingBlocksCount.
func (r *promResult) batcherPendingBlocksCount() (float64, bool) {
	if r == nil {
		return 0, false
	}
	if v, ok := r.getLabeled("pending_blocks_count", "stage", "added"); ok {
		return v, true
	}
	return r.get("pending_blocks_count")
}

func scrapePrometheus(ctx context.Context, url string) (*promResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: status %d", url, resp.StatusCode)
	}

	result := &promResult{
		metrics: make(map[string]float64, 128),
	}

	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := parsePromLine(line)
		if !ok {
			continue
		}
		result.metrics[name] = value
	}

	return result, nil
}

func parsePromLine(line string) (string, float64, bool) {
	// Split on last space to separate name from value.
	// Metric lines look like: metric_name{labels} 123.456
	// or: metric_name 123.456
	idx := strings.LastIndex(line, " ")
	if idx < 0 {
		idx = strings.LastIndex(line, "\t")
	}
	if idx < 0 {
		return "", 0, false
	}

	name := strings.TrimSpace(line[:idx])
	valStr := strings.TrimSpace(line[idx+1:])

	// Skip timestamps (line has 3 fields)
	if parts := strings.Fields(line); len(parts) > 2 {
		valStr = parts[1]
	}

	val, err := strconv.ParseFloat(valStr, 64)
	if err != nil {
		return "", 0, false
	}

	return name, val, true
}
