package proto

import (
	"bytes"
	"encoding/gob"
	"encoding/json"
	"testing"
)

// paneSnapshotWithoutAgent is PaneSnapshot as builds from before AgentKind
// know it, cut down to a few fields. A hot reload can leave such a server or
// client talking to a newer one.
type paneSnapshotWithoutAgent struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
	Lead bool   `json:"lead,omitempty"`
}

func TestPaneSnapshotAgentKindIsOptional(t *testing.T) {
	t.Parallel()

	encodings := []struct {
		name    string
		convert func(from, to any) error
	}{
		{name: "gob", convert: func(from, to any) error {
			var buf bytes.Buffer
			if err := gob.NewEncoder(&buf).Encode(from); err != nil {
				return err
			}
			return gob.NewDecoder(&buf).Decode(to)
		}},
		{name: "json", convert: func(from, to any) error {
			data, err := json.Marshal(from)
			if err != nil {
				return err
			}
			return json.Unmarshal(data, to)
		}},
	}
	for _, enc := range encodings {
		t.Run(enc.name, func(t *testing.T) {
			t.Parallel()

			old := paneSnapshotWithoutAgent{ID: 7, Name: "pane-7", Lead: true}

			var fromOld PaneSnapshot
			if err := enc.convert(old, &fromOld); err != nil {
				t.Fatal(err)
			}
			if fromOld.ID != 7 || fromOld.Name != "pane-7" || !fromOld.Lead || fromOld.AgentKind != "" {
				t.Errorf("snapshot from an old build = %+v, want pane 7 with no agent kind", fromOld)
			}

			var toOld paneSnapshotWithoutAgent
			if err := enc.convert(PaneSnapshot{ID: 7, Name: "pane-7", Lead: true, AgentKind: "codex"}, &toOld); err != nil {
				t.Fatal(err)
			}
			if toOld != old {
				t.Errorf("an old build reads %+v, want %+v", toOld, old)
			}

			var same PaneSnapshot
			if err := enc.convert(PaneSnapshot{ID: 7, AgentKind: "codex"}, &same); err != nil {
				t.Fatal(err)
			}
			if same.AgentKind != "codex" {
				t.Errorf("agent kind = %q, want codex", same.AgentKind)
			}
		})
	}
}
