package server

// Helpers still used by remote window mirroring and spawning into a mirrored
// window. They go away with the mirror manager.

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/weill-labs/amux/internal/config"
	"github.com/weill-labs/amux/internal/mux"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/remote"
)

// remoteWindowLeaf pairs one remote leaf pane with the data needed to build a
// local proxy pane for it: the remote pane ID, its name (for the RemoteRef), and
// its cell content dimensions.
type remoteWindowLeaf struct {
	remoteID uint32
	name     string
	cols     int
	rows     int
}

// planRemoteWindowLeaves walks a remote window snapshot's layout tree in leaf
// order and pairs each leaf with its pane name and content dimensions. Pure and
// unit-testable so the attach mutation stays thin. Returns an error when a leaf
// lacks a usable pane snapshot or the window has no panes.
func planRemoteWindowLeaves(ws proto.WindowSnapshot) ([]remoteWindowLeaf, error) {
	snapshots := paneSnapshotsByID(ws.Panes)
	leaves := make([]remoteWindowLeaf, 0)
	if err := collectRemoteWindowLeaves(ws.Root, snapshots, ws.Name, &leaves); err != nil {
		return nil, err
	}
	if len(leaves) == 0 {
		return nil, fmt.Errorf("remote window %q has no panes", ws.Name)
	}
	return leaves, nil
}

// remoteWindowSignature encodes a remote window's structure: split directions
// and leaf pane names, in tree order, excluding cell sizes. Two snapshots with
// the same signature differ only in geometry/metadata, so a window mirror can
// skip reconciliation. Add/remove/re-split all change the signature.
func remoteWindowSignature(ws proto.WindowSnapshot) string {
	names := paneSnapshotsByID(ws.Panes)
	b := strings.Builder{} // local accumulator (not a package-level var)
	writeRemoteWindowSignature(&b, ws.Root, names)
	return b.String()
}

func writeRemoteWindowSignature(b *strings.Builder, cell proto.CellSnapshot, names map[uint32]proto.PaneSnapshot) {
	if cell.IsLeaf {
		b.WriteByte('[')
		if pane, ok := names[cell.PaneID]; ok && pane.Name != "" {
			b.WriteString(pane.Name)
		} else {
			fmt.Fprintf(b, "#%d", cell.PaneID)
		}
		b.WriteByte(']')
		return
	}
	fmt.Fprintf(b, "(%d", cell.Dir)
	for _, child := range cell.Children {
		writeRemoteWindowSignature(b, child, names)
	}
	b.WriteByte(')')
}

// collectRemoteWindowLeaves appends one remoteWindowLeaf per leaf cell, in
// left-to-right tree order, resolving each leaf's pane name from snapshots.
func collectRemoteWindowLeaves(cell proto.CellSnapshot, snapshots map[uint32]proto.PaneSnapshot, windowName string, out *[]remoteWindowLeaf) error {
	if cell.IsLeaf {
		if cell.PaneID == 0 {
			return fmt.Errorf("remote window %q: leaf has no pane id", windowName)
		}
		pane, ok := snapshots[cell.PaneID]
		if !ok {
			return fmt.Errorf("remote window %q: no pane snapshot for leaf %d", windowName, cell.PaneID)
		}
		if pane.Name == "" {
			return fmt.Errorf("remote window %q: pane %d has no name", windowName, cell.PaneID)
		}
		*out = append(*out, remoteWindowLeaf{
			remoteID: cell.PaneID,
			name:     pane.Name,
			cols:     cell.W,
			rows:     mux.PaneContentHeight(cell.H),
		})
		return nil
	}
	for _, child := range cell.Children {
		if err := collectRemoteWindowLeaves(child, snapshots, windowName, out); err != nil {
			return err
		}
	}
	return nil
}

func lookupRemoteHost(name string) (config.Host, error) {
	cfg, err := loadRemoteConfig()
	if err != nil {
		return config.Host{}, err
	}
	host, ok := cfg.Remote.Hosts[name]
	if !ok {
		return config.Host{}, fmt.Errorf("remote %q not found", name)
	}
	return host, nil
}

func loadRemoteConfig() (*config.Config, error) {
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		return nil, err
	}
	if cfg.Remote.Hosts == nil {
		cfg.Remote.Hosts = make(map[string]config.Host)
	}
	return cfg, nil
}

func runRemoteOneShotCommand(parent context.Context, host config.Host, name string, args []string) (*proto.Message, error) {
	return runRemoteOneShotCommandWithDialer(parent, host, nil, name, args)
}

func runRemoteOneShotCommandWithDialer(parent context.Context, host config.Host, dialer remote.Dialer, name string, args []string) (*proto.Message, error) {
	ctx, cancel := context.WithTimeout(parent, remoteCommandTimeout)
	defer cancel()
	link := remote.NewLink(host, dialer)
	if err := link.Connect(ctx); err != nil {
		return nil, err
	}
	defer link.Close()
	if err := link.WriteMsg(&proto.Message{Type: proto.MsgTypeCommand, CmdName: name, CmdArgs: args}); err != nil {
		return nil, err
	}
	for {
		msg, err := link.ReadMsg()
		if err != nil {
			return nil, err
		}
		if msg.Type != proto.MsgTypeCmdResult {
			continue
		}
		if msg.CmdErr != "" {
			return nil, fmt.Errorf("%s", msg.CmdErr)
		}
		return msg, nil
	}
}

// windowPaneIDs returns the IDs of every leaf pane in a window, in tree order.
func windowPaneIDs(w *mux.Window) []uint32 {
	ids := make([]uint32, 0)
	if w == nil || w.Root == nil {
		return ids
	}
	w.Root.Walk(func(c *mux.LayoutCell) {
		if c.Pane != nil {
			ids = append(ids, c.Pane.ID)
		}
	})
	return ids
}

func paneSnapshotsByID(panes []proto.PaneSnapshot) map[uint32]proto.PaneSnapshot {
	out := make(map[uint32]proto.PaneSnapshot, len(panes))
	for _, pane := range panes {
		out[pane.ID] = pane
	}
	return out
}

const remoteCommandTimeout = 10 * time.Second
