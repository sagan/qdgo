package cronx

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

func TestResolveCronOpenBSDRandom(t *testing.T) {
	rng := rand.New(rand.NewPCG(42, 99))
	got, err := ResolveCronExpr("~ 3 * * *", "task1", rng)
	if err != nil {
		t.Fatalf("ResolveCronExpr: %v", err)
	}
	fields := strings.Fields(got)
	if len(fields) != 5 || fields[1] != "3" {
		t.Fatalf("unexpected resolved cron: %q", got)
	}
	min, err := strconv.Atoi(fields[0])
	if err != nil || min < 0 || min > 59 {
		t.Fatalf("minute out of range [0,59]: %q", fields[0])
	}
}

func TestResolveCronOpenBSDRange(t *testing.T) {
	rng := rand.New(rand.NewPCG(7, 13))
	for range 20 {
		got, err := ResolveCronExpr("0~30 3 * * *", "task1", rng)
		if err != nil {
			t.Fatalf("ResolveCronExpr: %v", err)
		}
		fields := strings.Fields(got)
		min, err := strconv.Atoi(fields[0])
		if err != nil || min < 0 || min > 30 {
			t.Fatalf("minute out of range [0,30]: %q", fields[0])
		}
	}

	if _, err := ResolveCronExpr("30~10 3 * * *", "task1", rng); err == nil {
		t.Fatal("expected inverted ~ range to fail")
	}
}

func TestResolveCronJenkinsHash(t *testing.T) {
	a1, err := ResolveCronExpr("H 3 * * *", "alpha", nil)
	if err != nil {
		t.Fatalf("ResolveCronExpr alpha: %v", err)
	}
	a2, err := ResolveCronExpr("H 3 * * *", "alpha", nil)
	if err != nil {
		t.Fatalf("ResolveCronExpr alpha 2nd: %v", err)
	}
	if a1 != a2 {
		t.Fatalf("expected deterministic H for same key: %q vs %q", a1, a2)
	}

	b, err := ResolveCronExpr("H(10-20) 3 * * *", "beta", nil)
	if err != nil {
		t.Fatalf("ResolveCronExpr beta: %v", err)
	}
	min, _ := strconv.Atoi(strings.Fields(b)[0])
	if min < 10 || min > 20 {
		t.Fatalf("expected H(10-20) in [10,20], got %d", min)
	}
}
