package booking

import (
	"testing"
	"time"
)

func TestValidateServiceDuration(t *testing.T) {
	start := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	if err := ValidateServiceDuration(start, start.Add(45*time.Minute), 45); err != nil {
		t.Fatalf("expected valid duration: %v", err)
	}
	if err := ValidateServiceDuration(start, start.Add(30*time.Minute), 45); err == nil {
		t.Fatal("expected duration mismatch error")
	}
}

func TestOverlaps(t *testing.T) {
	start := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	end := start.Add(time.Hour)
	if !Overlaps(start, end, start.Add(30*time.Minute), end.Add(30*time.Minute)) {
		t.Fatal("expected overlapping ranges")
	}
	if Overlaps(start, end, end, end.Add(time.Hour)) {
		t.Fatal("expected adjacent ranges not to overlap")
	}
}
