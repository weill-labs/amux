package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/mux"
)

// moveSession has pane-1 and pane-2 stacked in window 1 (editor), pane-3 alone
// in window 2 (solo), and pane-4 and pane-5 stacked in window 3 (logs). The
// editor window is active.
type moveSession struct {
	srv                *Server
	sess               *Session
	editor, solo, logs *mux.Window
}

func newMoveSession(t *testing.T) *moveSession {
	t.Helper()
	srv, sess, cleanup := newCommandTestSession(t)
	t.Cleanup(cleanup)

	var panes []*mux.Pane
	for id := uint32(1); id <= 5; id++ {
		panes = append(panes, newTestPane(sess, id, fmt.Sprintf("pane-%d", id)))
	}
	m := &moveSession{
		srv:    srv,
		sess:   sess,
		editor: newTestWindowWithPanes(t, sess, 1, "editor", panes[0], panes[1]),
		solo:   newTestWindowWithPanes(t, sess, 2, "solo", panes[2]),
		logs:   newTestWindowWithPanes(t, sess, 3, "logs", panes[3], panes[4]),
	}
	setSessionLayoutForTest(t, sess, m.editor.ID, []*mux.Window{m.editor, m.solo, m.logs}, panes...)
	return m
}

// picture lists the windows as "name[pane@x,y WxH ...]", with * on the active
// window and on each window's active pane, z on a zoomed pane and L on a lead.
func (m *moveSession) picture(t *testing.T) string {
	t.Helper()
	return mustSessionQuery(t, m.sess, func(sess *Session) string {
		var windows []string
		for _, w := range sess.Windows {
			var cells []string
			w.Root.Walk(func(c *mux.LayoutCell) {
				mark := ""
				if w.ActivePane == c.Pane {
					mark += "*"
				}
				if w.ZoomedPaneID == c.Pane.ID {
					mark += "z"
				}
				if w.IsLeadPane(c.Pane.ID) {
					mark += "L"
				}
				cells = append(cells, fmt.Sprintf("%d%s@%d,%d %dx%d", c.Pane.ID, mark, c.X, c.Y, c.W, c.H))
			})
			active := ""
			if w.ID == sess.ActiveWindowID {
				active = "*"
			}
			windows = append(windows, fmt.Sprintf("%s%s[%s]", w.Name, active, strings.Join(cells, " | ")))
		}
		return strings.Join(windows, "\n")
	})
}

func TestMoveToWindowCommand(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		setup      func(t *testing.T, m *moveSession)
		actor      uint32
		args       []string
		wantOutput string
		want       []string
	}{
		{
			name:       "new column at the right edge",
			args:       []string{"pane-1", "logs"},
			wantOutput: "Moved pane-1 to window 3 (logs)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 80x23]", "logs[4@0,0 40x11 | 5*@0,12 40x11 | 1@41,0 39x23]"},
		},
		{
			name:       "auto fills a column as spawn does",
			args:       []string{"pane-1", "2", "--auto"},
			wantOutput: "Moved pane-1 to window 2 (solo)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 80x11 | 1@0,12 80x11]", "logs[4@0,0 80x11 | 5*@0,12 80x11]"},
		},
		{
			name:       "auto starts a column when the others are full",
			args:       []string{"pane-1", "logs", "--auto"},
			wantOutput: "Moved pane-1 to window 3 (logs)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 80x23]", "logs[4@0,0 39x11 | 5*@0,12 39x11 | 1@40,0 40x23]"},
		},
		{
			name:       "pane in a window that is not active",
			args:       []string{"pane-4", "solo"},
			wantOutput: "Moved pane-4 to window 2 (solo)\n",
			want:       []string{"editor*[1@0,0 80x11 | 2*@0,12 80x11]", "solo[3*@0,0 40x23 | 4@41,0 39x23]", "logs[5*@0,0 80x23]"},
		},
		{
			name:       "a pane moves itself",
			actor:      2,
			args:       []string{"pane-2", "solo"},
			wantOutput: "Moved pane-2 to window 2 (solo)\n",
			want:       []string{"editor*[1*@0,0 80x23]", "solo[3*@0,0 40x23 | 2@41,0 39x23]", "logs[4@0,0 80x11 | 5*@0,12 80x11]"},
		},
		{
			name:       "last pane of a window that is not active",
			args:       []string{"pane-3", "3"},
			wantOutput: "Moved pane-3 to window 2 (logs) and closed empty window solo\n",
			want:       []string{"editor*[1@0,0 80x11 | 2*@0,12 80x11]", "logs[4@0,0 40x11 | 5*@0,12 40x11 | 3@41,0 39x23]"},
		},
		{
			name: "last pane of the active window",
			setup: func(_ *testing.T, m *moveSession) {
				m.sess.ActiveWindowID = m.solo.ID
			},
			args:       []string{"pane-3", "logs"},
			wantOutput: "Moved pane-3 to window 2 (logs) and closed empty window solo\n",
			want:       []string{"editor[1@0,0 80x11 | 2*@0,12 80x11]", "logs*[4@0,0 40x11 | 5*@0,12 40x11 | 3@41,0 39x23]"},
		},
		{
			name: "lead pane loses the role",
			setup: func(t *testing.T, m *moveSession) {
				if err := m.editor.SetLead(1); err != nil {
					t.Fatalf("SetLead: %v", err)
				}
			},
			args:       []string{"pane-1", "solo"},
			wantOutput: "Moved pane-1 to window 2 (solo)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 40x23 | 1@41,0 39x23]", "logs[4@0,0 80x11 | 5*@0,12 80x11]"},
		},
		{
			name: "target keeps its lead on the left",
			setup: func(t *testing.T, m *moveSession) {
				if err := m.logs.SetLead(4); err != nil {
					t.Fatalf("SetLead: %v", err)
				}
			},
			args:       []string{"pane-1", "logs", "--auto"},
			wantOutput: "Moved pane-1 to window 3 (logs)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 80x23]", "logs[4L@0,0 39x23 | 5*@40,0 40x11 | 1@40,12 40x11]"},
		},
		{
			name: "target whose only pane is a lead",
			setup: func(t *testing.T, m *moveSession) {
				if err := m.solo.SetLead(3); err != nil {
					t.Fatalf("SetLead: %v", err)
				}
			},
			args:       []string{"pane-1", "solo", "--auto"},
			wantOutput: "Moved pane-1 to window 2 (solo)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*L@0,0 39x23 | 1@40,0 40x23]", "logs[4@0,0 80x11 | 5*@0,12 80x11]"},
		},
		{
			name: "zoomed pane leaves its zoom behind",
			setup: func(t *testing.T, m *moveSession) {
				if err := m.editor.Zoom(1); err != nil {
					t.Fatalf("Zoom: %v", err)
				}
			},
			args:       []string{"pane-1", "solo"},
			wantOutput: "Moved pane-1 to window 2 (solo)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 40x23 | 1@41,0 39x23]", "logs[4@0,0 80x11 | 5*@0,12 80x11]"},
		},
		{
			name: "target stays zoomed",
			setup: func(t *testing.T, m *moveSession) {
				if err := m.logs.Zoom(5); err != nil {
					t.Fatalf("Zoom: %v", err)
				}
			},
			args:       []string{"pane-1", "logs", "--auto"},
			wantOutput: "Moved pane-1 to window 3 (logs)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 80x23]", "logs[4@0,0 39x11 | 5*z@0,12 39x11 | 1@40,0 40x23]"},
		},
		{
			name: "target of another size",
			setup: func(_ *testing.T, m *moveSession) {
				m.solo.Resize(121, 40)
			},
			args:       []string{"pane-1", "solo"},
			wantOutput: "Moved pane-1 to window 2 (solo)\n",
			want:       []string{"editor*[2*@0,0 80x23]", "solo[3*@0,0 60x40 | 1@61,0 60x40]", "logs[4@0,0 80x11 | 5*@0,12 80x11]"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := newMoveSession(t)
			if tt.setup != nil {
				mustSessionMutation(t, m.sess, func(*Session) { tt.setup(t, m) })
			}
			res := runTestCommandWithActor(t, m.srv, m.sess, tt.actor, "move-to-window", tt.args...)
			if res.cmdErr != "" {
				t.Fatalf("move-to-window error = %q", res.cmdErr)
			}
			if res.output != tt.wantOutput {
				t.Errorf("output = %q, want %q", res.output, tt.wantOutput)
			}
			if got, want := m.picture(t), strings.Join(tt.want, "\n"); got != want {
				t.Errorf("windows:\n%s\nwant:\n%s", got, want)
			}
			assertSessionLayoutConsistent(t, m.sess)
		})
	}
}

func TestMoveToWindowCommandErrorsChangeNothing(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "no window", args: []string{"pane-1"}, wantErr: "usage: move-to-window <pane> <window> [--auto]"},
		{name: "unknown flag", args: []string{"pane-1", "2", "--focus"}, wantErr: "usage: move-to-window <pane> <window> [--auto]"},
		{name: "missing pane", args: []string{"pane-77", "2"}, wantErr: `pane "pane-77" not found`},
		{name: "missing window", args: []string{"pane-1", "9"}, wantErr: `window "9" not found`},
		{name: "same window", args: []string{"pane-1", "editor"}, wantErr: "pane-1 is already in window 1 (editor)"},
		{name: "pane in no window", args: []string{"hidden", "2"}, wantErr: "hidden is not in any window"},
		{name: "no room for a column", args: []string{"pane-1", "solo"}, wantErr: "cannot move pane-1 to window 2 (solo): not enough space to split (4 < 5)"},
		{name: "no room to fill", args: []string{"pane-1", "solo", "--auto"}, wantErr: "cannot move pane-1 to window 2 (solo): not enough space to split (4 < 5)"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := newMoveSession(t)
			mustSessionMutation(t, m.sess, func(sess *Session) {
				m.solo.Resize(4, 4)
				hidden := newTestPane(sess, 6, "hidden")
				hidden.Meta.Dormant = true
				sess.Panes = append(sess.Panes, hidden)
			})
			before := describeWindows(t, m.sess)

			res := runTestCommand(t, m.srv, m.sess, "move-to-window", tt.args...)
			if res.cmdErr != tt.wantErr {
				t.Errorf("error = %q, want %q", res.cmdErr, tt.wantErr)
			}
			if after := describeWindows(t, m.sess); after != before {
				t.Errorf("failed move changed the session\nbefore:\n%s\nafter:\n%s", before, after)
			}
		})
	}
}

// Hovering over a tab during a drag shows that window, so a pane can be
// dropped back on its own window's tab. That is a change of mind, not an error.
func TestDraggingPaneOntoItsOwnWindowIsSilent(t *testing.T) {
	t.Parallel()

	m := newMoveSession(t)
	before := describeWindows(t, m.sess)
	res := runTestCommand(t, m.srv, m.sess, "move-pane-to-window", "pane-1", "editor")
	if res.cmdErr != "" || res.output != "" {
		t.Errorf("output, error = %q, %q; want nothing", res.output, res.cmdErr)
	}
	if after := describeWindows(t, m.sess); after != before {
		t.Errorf("windows changed\nbefore:\n%s\nafter:\n%s", before, after)
	}
}

func TestDropPaneAcrossWindowsLandsWhereItWasDropped(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		args []string
		want string
	}{
		{name: "beside a pane", args: []string{"pane-1", "pane-5", "left"}, want: "logs*[4@0,0 80x11 | 1@0,12 40x11 | 5*@41,12 39x11]"},
		{name: "on the root edge", args: []string{"pane-1", "root", "top"}, want: "logs*[1@0,0 80x7 | 4@0,8 80x7 | 5*@0,16 80x7]"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			m := newMoveSession(t)
			mustSessionMutation(t, m.sess, func(sess *Session) { sess.ActiveWindowID = m.logs.ID })
			if res := runTestCommand(t, m.srv, m.sess, "drop-pane", tt.args...); res.cmdErr != "" {
				t.Fatalf("drop-pane error = %q", res.cmdErr)
			}
			want := "editor[2*@0,0 80x23]\nsolo[3*@0,0 80x23]\n" + tt.want
			if got := m.picture(t); got != want {
				t.Errorf("windows:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}
