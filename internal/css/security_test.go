package css

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"
)

func TestSecurity_VarBillionLaughsBounded(t *testing.T) {
	vars := map[string]string{
		"--v15": strings.Repeat("x", 64),
	}
	for i := 14; i >= 0; i-- {
		next := fmt.Sprintf("var(--v%d)", i+1)
		vars[fmt.Sprintf("--v%d", i)] = next + " " + next + " " + next + " " + next
	}
	start := time.Now()
	out, ok := ResolveVars("var(--v0)", func(name string) (string, bool) {
		v, exists := vars[name]
		return v, exists
	})
	if time.Since(start) > time.Second {
		t.Fatalf("var() expansion took too long: %v", time.Since(start))
	}
	if ok || len(out) > maxVarExpansion {
		t.Fatalf("expected exponential var() chain to be aborted, got ok=%v len=%d", ok, len(out))
	}
}

func TestSecurity_DeepAtRuleNestingBounded(t *testing.T) {
	input := strings.Repeat("@media all { ", 20000) + "div { color: red; }" + strings.Repeat(" }", 20000)
	start := time.Now()
	sh := ParseStylesheet([]byte(input))
	if sh == nil {
		t.Fatal("expected non-nil stylesheet")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("deeply nested @media took too long: %v", time.Since(start))
	}
}

func TestSecurity_DeepCalcNestingAndNonFiniteLengths(t *testing.T) {
	deepCalc := strings.Repeat("calc(", 5000) + "1px" + strings.Repeat(")", 5000)
	if _, ok := ParseLength(deepCalc); ok {
		t.Fatal("expected deeply nested calc() to be rejected")
	}

	for _, expr := range []string{
		"1e308px",
		"calc(1e38px * 1e38)",
		"calc(0px / 0)",
		"calc(10px / 0)",
	} {
		if l, ok := ParseLength(expr); ok {
			f := float64(l.Value)
			if math.IsNaN(f) || math.IsInf(f, 0) || math.Abs(f) > maxCSSLength {
				t.Fatalf("ParseLength(%q) returned unsafe value %v", expr, l.Value)
			}
		}
	}

	if n, ok := ParseNumber("1e308"); ok {
		if math.IsNaN(float64(n)) || math.IsInf(float64(n), 0) {
			t.Fatalf("ParseNumber returned non-finite value %v", n)
		}
	}
}
