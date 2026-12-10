package client

import "testing"

func TestShowWindowRenamePromptOnRenderLoop(t *testing.T) {
	t.Parallel()

	cr := buildTestRenderer(t)
	msgCh := startTestRenderLoop(t, cr)
	if !showRenamePromptOnRenderLoop(cr, msgCh, (*ClientRenderer).ShowWindowRenamePrompt) {
		t.Fatal("showWindowRenamePromptOnRenderLoop should succeed with an active window")
	}

	cr = NewClientRenderer(80, 24)
	if showRenamePromptOnRenderLoop(cr, nil, (*ClientRenderer).ShowWindowRenamePrompt) {
		t.Fatal("showWindowRenamePromptOnRenderLoop should fail without a layout")
	}
}
