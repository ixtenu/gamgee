//go:build !nogui && darwin

package gui

import (
	"testing"
	"time"
)

func TestDarwinTerminateHandler(t *testing.T) {
	called := 0
	cleanup := installTerminateHandler(func() { called++ })
	defer cleanup()

	postTerminateForTest()
	if called != 1 {
		t.Fatalf("terminate handler called %d times, want 1", called)
	}
	// A second notification must not run the handler again.
	postTerminateForTest()
	if called != 1 {
		t.Fatalf("terminate handler called %d times after second notification, want 1", called)
	}
}

func TestDarwinScrollClassification(t *testing.T) {
	tsDiscrete := 12.5
	tsPrecise := 13.25
	recordScrollEvent(tsDiscrete, true)
	recordScrollEvent(tsPrecise, false)

	tDiscrete := time.Duration(tsDiscrete*float64(time.Second) + .5)
	tPrecise := time.Duration(tsPrecise*float64(time.Second) + .5)

	if !isDiscreteScroll(tDiscrete) {
		t.Fatalf("isDiscreteScroll(%v) = false, want true", tDiscrete)
	}
	if isDiscreteScroll(tPrecise) {
		t.Fatalf("isDiscreteScroll(%v) = true, want false", tPrecise)
	}
	if isDiscreteScroll(0) {
		t.Fatalf("isDiscreteScroll(0) = true, want false")
	}
	if isDiscreteScroll(99 * time.Second) {
		t.Fatalf("isDiscreteScroll(unseen) = true, want false")
	}
}
