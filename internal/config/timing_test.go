package config

import (
	"testing"
	"time"
)

func TestRenderFrameIntervalDefault(t *testing.T) {
	t.Parallel()

	if got := RenderFrameInterval; got != 16*time.Millisecond {
		t.Fatalf("RenderFrameInterval = %v, want %v", got, 16*time.Millisecond)
	}
}

func TestRenderBackgroundCapDefaults(t *testing.T) {
	t.Parallel()

	if got := RenderBackgroundFrameInterval; got != 50*time.Millisecond {
		t.Fatalf("RenderBackgroundFrameInterval = %v, want 50ms (20fps)", got)
	}
	if got := RenderTypingWindow; got != 500*time.Millisecond {
		t.Fatalf("RenderTypingWindow = %v, want 500ms", got)
	}
}
