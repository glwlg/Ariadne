package launcherwindow

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestReservedRelativePositionUsesExpandedLauncherHeight(t *testing.T) {
	display := mygo.Display{WorkArea: mygo.Rectangle{Width: 1920, Height: 1040}}

	x, y, ok := ReservedRelativePosition(display)

	if !ok {
		t.Fatal("expected reserved launcher position")
	}
	if x != 420 || y != 200 {
		t.Fatalf("unexpected reserved position: %d,%d", x, y)
	}
}

func TestReservedPositionOffsetsByWorkAreaOrigin(t *testing.T) {
	display := mygo.Display{WorkArea: mygo.Rectangle{X: 1920, Y: 40, Width: 1920, Height: 1040}}

	x, y, ok := ReservedPosition(display)

	if !ok {
		t.Fatal("expected reserved absolute position")
	}
	if x != 2340 || y != 240 {
		t.Fatalf("unexpected absolute reserved position: %d,%d", x, y)
	}
}

func TestReservedRelativePositionClampsSmallScreens(t *testing.T) {
	display := mygo.Display{WorkArea: mygo.Rectangle{Width: 700, Height: 400}}

	x, y, ok := ReservedRelativePosition(display)

	if !ok {
		t.Fatal("expected reserved launcher position")
	}
	if x != 0 || y != 0 {
		t.Fatalf("small work area should clamp to origin, got %d,%d", x, y)
	}
}

func TestSizeKeepsCollapsedAndExpandedWidthsAligned(t *testing.T) {
	collapsedWidth, collapsedHeight := Size(false)
	expandedWidth, expandedHeight := Size(true)

	if collapsedWidth != Width || expandedWidth != Width {
		t.Fatalf("launcher widths should stay aligned, got collapsed=%d expanded=%d", collapsedWidth, expandedWidth)
	}
	if collapsedHeight != CollapsedHeight || expandedHeight != ExpandedHeight {
		t.Fatalf("unexpected launcher heights: collapsed=%d expanded=%d", collapsedHeight, expandedHeight)
	}
	if collapsedWidth != 1080 || expandedWidth != 1080 || collapsedHeight != 96 || expandedHeight != 640 {
		t.Fatalf("unexpected launcher geometry: collapsed=%dx%d expanded=%dx%d", collapsedWidth, collapsedHeight, expandedWidth, expandedHeight)
	}
}
