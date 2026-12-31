package render

import (
	"fmt"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/agentsession"
	"github.com/weill-labs/amux/internal/config"
)

const (
	claude      = agentsession.KindClaude
	codex       = agentsession.KindCodex
	antigravity = agentsession.KindAntigravity
	shell       = ""
)

func TestProgramIcons(t *testing.T) {
	t.Parallel()

	const compact, powerline = config.StatusStyleCompact, config.StatusStylePowerline
	// The icon's colors say what the pane's state is, whatever the program.
	states := []struct {
		name string
		look spinnerLook
		want string
	}{
		{name: "compact active", look: spinnerLook{style: compact, active: true}, want: "blue on surface0"},
		{name: "compact idle", look: spinnerLook{style: compact}, want: "dim on surface0"},
		{name: "compact lead", look: spinnerLook{style: compact, lead: true}, want: "dim on surface0"},
		{name: "compact active lead", look: spinnerLook{style: compact, active: true, lead: true}, want: "blue on surface0"},
		{name: "powerline active", look: spinnerLook{style: powerline, active: true}, want: "surface0 on blue"},
		{name: "powerline idle", look: spinnerLook{style: powerline}, want: "surface0 on dim"},
		{name: "powerline lead", look: spinnerLook{style: powerline, lead: true}, want: "surface0 on dim"},
		{name: "powerline active lead", look: spinnerLook{style: powerline, active: true, lead: true}, want: "surface0 on blue"},
	}
	programs := []struct {
		name, agent, icon string
	}{
		{name: "claude", agent: claude, icon: "\U000f06c4"},
		{name: "codex", agent: codex, icon: "\U000f0768"},
		{name: "antigravity", agent: antigravity, icon: "\U000f0463"},
		{name: "shell", agent: shell, icon: "\U000f07b7"},
		{name: "unknown agent", agent: "newagent", icon: "\U000f07b7"},
	}
	for _, state := range states {
		for _, program := range programs {
			for _, full := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/full=%v", state.name, program.name, full), func(t *testing.T) {
					t.Parallel()

					look := state.look
					look.agent, look.width = program.agent, 30
					comp := newSpinnerLookCompositor()
					comp.SetIconSet(NerdFontIconSet())
					screen, write := newSpinnerLookTerminal(t)

					look.idle = true
					write(look.draw(comp, full, 0))
					idle := screen.Render()
					if got, want := describeStatusCells(screen, 1), program.icon+" "+state.want; got != want {
						t.Errorf("idle icon = %q, want %q", got, want)
					}
					if got := strings.Contains(idle, "[lead]"); got != look.lead {
						t.Errorf("[lead] label shown = %v, want %v", got, look.lead)
					}

					look.idle = false
					write(look.draw(comp, full, 0))
					if got := describeStatusCells(screen, 1); !strings.HasPrefix(got, "⣾ ") {
						t.Errorf("busy icon = %q, want the spinner", got)
					}

					look.idle = true
					write(look.draw(comp, full, 1))
					if after := screen.Render(); after != idle {
						t.Errorf("idle again:\n%q\nwant the screen from before:\n%q", after, idle)
					}
				})
			}
		}
	}
}

func TestStatusIconFollowsStateWithoutProgramIcons(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		active         bool
		pane           statusPaneData
		unicode, ascii string
	}{
		{name: "active", active: true, unicode: "●", ascii: "*"},
		{name: "active idle", active: true, pane: statusPaneData{idle: true}, unicode: "●", ascii: "*"},
		{name: "idle", pane: statusPaneData{idle: true}, unicode: "◇", ascii: "."},
		{name: "busy", unicode: "○", ascii: "o"},
		{name: "lead", pane: statusPaneData{lead: true, idle: true}, unicode: "▶", ascii: ">"},
		{name: "active lead", active: true, pane: statusPaneData{lead: true}, unicode: "▶", ascii: ">"},
	}
	for _, tt := range tests {
		for _, agent := range []string{claude, codex, antigravity, shell} {
			t.Run(tt.name+"/"+agent, func(t *testing.T) {
				t.Parallel()

				pane := tt.pane
				pane.agentKind = agent
				if got := paneStatusIcon(tt.active, &pane, UnicodeIconSet()); got != tt.unicode {
					t.Errorf("unicode icon = %q, want %q", got, tt.unicode)
				}
				if got := paneStatusIcon(tt.active, &pane, ASCIIIconSet()); got != tt.ascii {
					t.Errorf("ascii icon = %q, want %q", got, tt.ascii)
				}
			})
		}
	}
}

// A program icon of another width than the state icon must count in the room
// left for pull requests and issues.
func TestStatusWidthCountsProgramIcon(t *testing.T) {
	t.Parallel()

	icons := UnicodeIconSet()
	icons.ProgramClaude = "CC"
	pane := &statusPaneData{name: "pane-1", agentKind: claude}
	if got, want := paneStatusBaseWidthWithIcons(true, pane, icons), len("CC [pane-1]"); got != want {
		t.Fatalf("status width = %d, want %d", got, want)
	}
}
