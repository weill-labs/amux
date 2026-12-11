package mux

import "github.com/weill-labs/amux/internal/agentsession"

// ApplyAgentSession caches the agent session detected in the pane's
// foreground process. Only call from the session event loop.
func (p *Pane) ApplyAgentSession(info agentsession.Info) {
	p.liveAgent = info
}

// AgentSession returns the last-detected agent session; the zero value when
// none was detected.
func (p *Pane) AgentSession() agentsession.Info {
	return p.liveAgent
}
