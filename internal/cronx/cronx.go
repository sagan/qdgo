package cronx

import (
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"strconv"
	"strings"

	"github.com/robfig/cron/v3"
)

type fieldBounds struct {
	min int
	max int
}

var standardBounds = [5]fieldBounds{
	{0, 59}, // minute
	{0, 23}, // hour
	{1, 31}, // day of month
	{1, 12}, // month
	{0, 6},  // day of week
}

// ResolveCronExpr expands OpenBSD (~, A~B) and Jenkins (H, H(A-B)) tokens into
// a standard 5-field cron expression and validates it with robfig/cron.
// If rng is nil, a fresh default random source is used for ~ tokens.
func ResolveCronExpr(expr string, seedKey string, rng *rand.Rand) (string, error) {
	fields := strings.Fields(strings.TrimSpace(expr))
	if len(fields) != 5 {
		return "", fmt.Errorf("cron expression must have 5 fields, got %d (%q)", len(fields), expr)
	}

	out := make([]string, 5)
	for i, f := range fields {
		b := standardBounds[i]
		resolved, err := resolveField(f, i, b.min, b.max, seedKey, rng)
		if err != nil {
			return "", fmt.Errorf("cron field %d (%q): %w", i+1, f, err)
		}
		out[i] = resolved
	}

	result := strings.Join(out, " ")
	if _, err := cron.ParseStandard(result); err != nil {
		return "", fmt.Errorf("invalid cron expression %q (resolved %q): %w", expr, result, err)
	}
	return result, nil
}

func resolveField(field string, fieldIdx, minVal, maxVal int, seedKey string, rng *rand.Rand) (string, error) {
	// Comma-separated list support (e.g. "0~10,30~40")
	if strings.Contains(field, ",") {
		parts := strings.Split(field, ",")
		resolvedParts := make([]string, len(parts))
		for idx, p := range parts {
			rp, err := resolveField(strings.TrimSpace(p), fieldIdx, minVal, maxVal, fmt.Sprintf("%s#%d", seedKey, idx), rng)
			if err != nil {
				return "", err
			}
			resolvedParts[idx] = rp
		}
		return strings.Join(resolvedParts, ","), nil
	}

	// OpenBSD full-range random: ~
	if field == "~" {
		return strconv.Itoa(pickRandom(minVal, maxVal, rng)), nil
	}

	// OpenBSD bounded random: A~B
	if strings.Contains(field, "~") {
		parts := strings.Split(field, "~")
		if len(parts) != 2 {
			return "", fmt.Errorf("invalid ~ range %q", field)
		}
		lo, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		hi, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 != nil || err2 != nil {
			return "", fmt.Errorf("invalid ~ bounds in %q", field)
		}
		if lo < minVal || hi > maxVal || lo > hi {
			return "", fmt.Errorf("~ range %d~%d out of bounds [%d, %d]", lo, hi, minVal, maxVal)
		}
		return strconv.Itoa(pickRandom(lo, hi, rng)), nil
	}

	// Jenkins Pipeline hash: H or H(A-B)
	if field == "H" || field == "h" {
		return strconv.Itoa(pickHash(minVal, maxVal, fieldIdx, seedKey)), nil
	}
	upper := strings.ToUpper(field)
	if strings.HasPrefix(upper, "H(") && strings.HasSuffix(upper, ")") {
		inner := upper[2 : len(upper)-1]
		parts := strings.Split(inner, "-")
		if len(parts) != 2 {
			return "", fmt.Errorf("invalid H(...) range %q", field)
		}
		lo, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
		hi, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err1 != nil || err2 != nil {
			return "", fmt.Errorf("invalid H(...) bounds in %q", field)
		}
		if lo < minVal || hi > maxVal || lo > hi {
			return "", fmt.Errorf("H range %d-%d out of bounds [%d, %d]", lo, hi, minVal, maxVal)
		}
		return strconv.Itoa(pickHash(lo, hi, fieldIdx, seedKey)), nil
	}

	return field, nil
}

func pickRandom(lo, hi int, rng *rand.Rand) int {
	span := hi - lo + 1
	if span <= 1 {
		return lo
	}
	if rng != nil {
		return lo + rng.IntN(span)
	}
	return lo + rand.IntN(span)
}

func pickHash(lo, hi, fieldIdx int, seedKey string) int {
	span := hi - lo + 1
	if span <= 1 {
		return lo
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(seedKey))
	_, _ = h.Write([]byte{':'})
	_, _ = h.Write([]byte(strconv.Itoa(fieldIdx)))
	return lo + int(h.Sum64()%uint64(span))
}
