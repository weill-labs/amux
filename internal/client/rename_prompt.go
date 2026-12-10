package client

import (
	"fmt"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/weill-labs/amux/internal/bubblesutil"
	"github.com/weill-labs/amux/internal/render"
)

const (
	windowRenamePromptTitle = "rename-window"
	paneRenamePromptTitle   = "rename-pane"
)

type promptCommand struct {
	command string
	args    []string
	bell    bool
}

// renamePromptState is the text prompt opened by the rename-window and
// rename-pane bindings. At most one rename prompt is open at a time.
type renamePromptState struct {
	title string
	input bubblesutil.TextInputState
	// submit returns the command to send for value, or false to reject the
	// value with a bell and keep the prompt open.
	submit func(value string) (promptCommand, bool)
}

func newWindowRenamePrompt() *renamePromptState {
	return &renamePromptState{
		title: windowRenamePromptTitle,
		submit: func(value string) (promptCommand, bool) {
			if value == "" {
				return promptCommand{}, false
			}
			return promptCommand{command: "rename-window", args: []string{value}}, true
		},
	}
}

func newPaneRenamePrompt(paneRef string) *renamePromptState {
	return &renamePromptState{
		title: paneRenamePromptTitle,
		submit: func(value string) (promptCommand, bool) {
			if !validPaneRenamePromptName(value) {
				return promptCommand{}, false
			}
			return promptCommand{command: "rename", args: []string{paneRef, value}}, true
		},
	}
}

func validPaneRenamePromptName(name string) bool {
	return name != "" &&
		!strings.Contains(name, "/") &&
		strings.IndexFunc(name, unicode.IsSpace) < 0
}

func cloneRenamePromptState(src *renamePromptState) *renamePromptState {
	if src == nil {
		return nil
	}
	dst := *src
	return &dst
}

// RenamePromptTitle returns the title of the open rename prompt, or "" when
// none is open.
func (cr *ClientRenderer) RenamePromptTitle() string {
	if prompt := cr.loadState().ui.renamePrompt; prompt != nil {
		return prompt.title
	}
	return ""
}

func (cr *ClientRenderer) RenamePromptActive() bool {
	return cr.loadState().ui.renamePrompt != nil
}

// ShowWindowRenamePrompt opens the rename-window prompt for the active window.
func (cr *ClientRenderer) ShowWindowRenamePrompt() bool {
	windows, activeWindowID := cr.renderer.WindowSnapshots()
	for _, ws := range windows {
		if ws.ID == activeWindowID {
			cr.showRenamePrompt(newWindowRenamePrompt())
			return true
		}
	}
	return false
}

// ShowPaneRenamePrompt opens the rename-pane prompt for the active pane.
func (cr *ClientRenderer) ShowPaneRenamePrompt() bool {
	paneID := cr.ActivePaneID()
	if paneID == 0 {
		return false
	}
	pane, ok := cr.renderer.PaneInfoSnapshot(paneID)
	if !ok {
		return false
	}
	paneRef := pane.Name
	if paneRef == "" {
		paneRef = fmt.Sprintf("%d", paneID)
	}
	cr.showRenamePrompt(newPaneRenamePrompt(paneRef))
	return true
}

func (cr *ClientRenderer) showRenamePrompt(prompt *renamePromptState) {
	result := cr.reduceUI(uiActionShowRenamePrompt{prompt: prompt})
	cr.emitUIEvents(result.uiEvents)
}

func (cr *ClientRenderer) HideRenamePrompt() bool {
	changed, result := updateClientStateValue(cr, func(next *clientSnapshot) (bool, clientUIResult) {
		changed := next.ui.renamePrompt != nil
		return changed, next.ui.reduce(uiActionHideRenamePrompt{})
	})
	cr.emitUIEvents(result.uiEvents)
	return changed
}

func (cr *ClientRenderer) HandleRenamePromptInput(raw []byte) promptCommand {
	if len(raw) == 0 {
		return promptCommand{}
	}
	if !cr.RenamePromptActive() {
		return promptCommand{}
	}

	result := promptCommand{}
	for len(raw) > 0 {
		msg, consumed, ok := bubblesutil.DecodeKey(raw)
		if !ok || consumed <= 0 {
			result.bell = true
			raw = raw[1:]
			continue
		}
		raw = raw[consumed:]

		switch msg.Type {
		case tea.KeyEsc:
			cr.HideRenamePrompt()
			return promptCommand{}
		case tea.KeyEnter:
			return cr.submitRenamePrompt()
		default:
			if bubblesutil.IsTextInputKey(msg.Type) {
				cr.applyRenamePromptKey(msg)
				continue
			}
			result.bell = true
		}
	}
	return result
}

func (cr *ClientRenderer) applyRenamePromptKey(msg tea.KeyMsg) {
	cr.updateState(func(next *clientSnapshot) clientUIResult {
		if next.ui.renamePrompt == nil {
			return clientUIResult{}
		}
		next.ui.renamePrompt = cloneRenamePromptState(next.ui.renamePrompt)
		next.ui.renamePrompt.input.Update(msg)
		next.ui.dirty = true
		return clientUIResult{}
	})
}

func (cr *ClientRenderer) submitRenamePrompt() promptCommand {
	command, result := updateClientStateValue(cr, func(next *clientSnapshot) (promptCommand, clientUIResult) {
		if next.ui.renamePrompt == nil {
			return promptCommand{}, clientUIResult{}
		}
		command, ok := next.ui.renamePrompt.submit(next.ui.renamePrompt.input.Value)
		if !ok {
			return promptCommand{bell: true}, clientUIResult{}
		}
		return command, next.ui.reduce(uiActionHideRenamePrompt{})
	})
	cr.emitUIEvents(result.uiEvents)
	return command
}

func (cr *ClientRenderer) renamePromptOverlayFromSnapshot(state *clientSnapshot) *render.TextInputOverlay {
	if state.ui.renamePrompt == nil {
		return nil
	}
	return &render.TextInputOverlay{
		Title: state.ui.renamePrompt.title,
		Input: state.ui.renamePrompt.input.Value,
	}
}
