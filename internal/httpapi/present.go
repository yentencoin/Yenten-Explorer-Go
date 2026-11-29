package httpapi

import (
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"
)

// Yenten monetary constants (chainparams/amount.h): 1 YTN = 1e8 units, subsidy
// 50 YTN halving every 800000 blocks.
const (
	unitsPerYTN     int64 = 100_000_000
	subsidyInterval int64 = 800_000
	initialSubsidy  int64 = 50 * unitsPerYTN
)

// minedSupply returns the total block subsidy emitted from genesis through the
// given height (inclusive), computed purely from the schedule (no DB access).
func minedSupply(height int64) int64 {
	if height < 0 {
		return 0
	}
	var total int64
	subsidy := initialSubsidy
	for era := int64(0); ; era++ {
		start := era * subsidyInterval
		if start > height {
			break
		}
		end := start + subsidyInterval - 1
		if end > height {
			end = height
		}
		total += (end - start + 1) * subsidy
		subsidy >>= 1
		if subsidy == 0 {
			break
		}
	}
	return total
}

func nextHalvingHeight(height int64) int64 {
	if height < 0 {
		return subsidyInterval
	}
	return (height/subsidyInterval + 1) * subsidyInterval
}

func halvingPct(height int64) int {
	if height < 0 {
		return 0
	}
	p := float64(height%subsidyInterval) / float64(subsidyInterval) * 100
	return int(math.Round(p))
}

// fmtInt formats any integer with thousands separators.
func fmtInt(v interface{}) string {
	var n int64
	switch x := v.(type) {
	case int:
		n = int64(x)
	case int32:
		n = int64(x)
	case int64:
		n = x
	case uint:
		n = int64(x)
	case uint32:
		n = int64(x)
	case uint64:
		n = int64(x)
	default:
		return fmt.Sprintf("%v", v)
	}
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	var b strings.Builder
	l := len(s)
	for i, c := range s {
		if i > 0 && (l-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// fmtYTN renders minimal units as a YTN string with 8 decimals trimmed.
func fmtYTN(v int64) string {
	neg := v < 0
	if neg {
		v = -v
	}
	whole := v / unitsPerYTN
	frac := v % unitsPerYTN
	out := fmt.Sprintf("%s.%08d", fmtInt(whole), frac)
	out = strings.TrimRight(out, "0")
	if strings.HasSuffix(out, ".") {
		out += "00"
	}
	if neg {
		out = "-" + out
	}
	return out
}

// fmtCompact renders a large float compactly (K/M/G/T).
func fmtCompact(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "—"
	}
	abs := math.Abs(f)
	switch {
	case abs >= 1e15:
		return fmt.Sprintf("%.2f P", f/1e15)
	case abs >= 1e12:
		return fmt.Sprintf("%.2f T", f/1e12)
	case abs >= 1e9:
		return fmt.Sprintf("%.2f G", f/1e9)
	case abs >= 1e6:
		return fmt.Sprintf("%.2f M", f/1e6)
	case abs >= 1e3:
		return fmt.Sprintf("%.2f K", f/1e3)
	case abs >= 1:
		return fmt.Sprintf("%.2f", f)
	default:
		return fmt.Sprintf("%.6f", f)
	}
}

// fmtDiff formats a difficulty value compactly.
func fmtDiff(f float64) string { return fmtCompact(f) }

// fmtHashrate formats a hashes/second value compactly with unit.
func fmtHashrate(f float64) string { return fmtCompact(f) + " H/s" }

// sparklineSVG renders a small inline SVG sparkline for chronological values.
func sparklineSVG(values []float64) template.HTML {
	const w, h = 240.0, 48.0
	if len(values) < 2 {
		return ""
	}
	minV, maxV := values[0], values[0]
	for _, v := range values {
		if v < minV {
			minV = v
		}
		if v > maxV {
			maxV = v
		}
	}
	span := maxV - minV
	if span <= 0 {
		span = 1
	}
	var pts strings.Builder
	for i, v := range values {
		x := w * float64(i) / float64(len(values)-1)
		y := h - 2 - (v-minV)/span*(h-4)
		if i > 0 {
			pts.WriteByte(' ')
		}
		fmt.Fprintf(&pts, "%.1f,%.1f", x, y)
	}
	p := pts.String()
	svg := fmt.Sprintf(
		`<svg class="spark" viewBox="0 0 %g %g" preserveAspectRatio="none" role="img" aria-hidden="true">`+
			`<polygon class="spark-area" points="0,%g %s %g,%g"></polygon>`+
			`<polyline class="spark-line" points="%s"></polyline></svg>`,
		w, h, h, p, w, h, p)
	return template.HTML(svg)
}

// reversedSeries extracts a float series (newest-first input) in chronological
// order using the given selector.
func reversedSeries(blocks []float64) []float64 {
	out := make([]float64, len(blocks))
	for i := range blocks {
		out[i] = blocks[len(blocks)-1-i]
	}
	return out
}

// statusClass maps an indexer phase/mode to a CSS class.
func statusClass(phase, mode string) string {
	switch phase {
	case "live":
		return "live"
	case "snapshot":
		return "snapshot"
	}
	if mode == "archive" {
		return "snapshot"
	}
	return "syncing"
}

// statusLabel returns a human label for the pill.
func statusLabel(phase, mode string) string {
	switch statusClass(phase, mode) {
	case "live":
		return "LIVE"
	case "snapshot":
		return "SNAPSHOT"
	default:
		return "SYNCING"
	}
}

// formatTime renders a unix time as a UTC date-time string.
func formatTime(t uint32) string {
	if t == 0 {
		return "—"
	}
	return time.Unix(int64(t), 0).UTC().Format("2006-01-02 15:04:05 UTC")
}

// truncate shortens a long string with an ellipsis in the middle.
func truncate(s string, head, tail int) string {
	if len(s) <= head+tail+1 {
		return s
	}
	return s[:head] + "…" + s[len(s)-tail:]
}
