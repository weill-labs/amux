package mux

import (
	"testing"

	"github.com/weill-labs/amux/internal/agentsession"
)

func TestPaneAgentSession(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		info agentsession.Info
	}{
		{name: "claude session", info: agentsession.Info{Kind: agentsession.KindClaude, SessionID: "abc", State: "idle"}},
		{name: "cleared", info: agentsession.Info{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := fakePaneID(1)
			p.ApplyAgentSession(agentsession.Info{Kind: agentsession.KindCodex})
			p.ApplyAgentSession(tt.info)
			if got := p.AgentSession(); got != tt.info {
				t.Fatalf("AgentSession() = %+v, want %+v", got, tt.info)
			}
		})
	}
}
