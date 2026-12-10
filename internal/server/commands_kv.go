package server

import (
	"github.com/weill-labs/amux/internal/mux"
	metacmd "github.com/weill-labs/amux/internal/server/commands/meta"
)

func setPaneKVValue(pane *mux.Pane, key, value string) error {
	return metacmd.SetPaneKVValue(pane, key, value)
}
