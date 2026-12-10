package render

import (
	"testing"

	"github.com/weill-labs/amux/internal/proto"
)

func TestPaneMetaReadsPaneSnapshot(t *testing.T) {
	t.Parallel()

	meta := PaneMeta{Info: proto.PaneSnapshot{
		ID:            7,
		Name:          "pane-7",
		Host:          "gpu",
		Task:          "build",
		Color:         "f5e0dc",
		Idle:          true,
		Lead:          true,
		KV:            map[string]string{"issue": "LAB-1"},
		TrackedPRs:    []proto.TrackedPR{{Number: 42}},
		TrackedIssues: []proto.TrackedIssue{{ID: "LAB-2"}},
	}}

	if meta.ID() != 7 || meta.Name() != "pane-7" || meta.Host() != "gpu" || meta.Task() != "build" ||
		meta.Color() != "f5e0dc" || !meta.Idle() || !meta.IsLead() || meta.Issue() != "LAB-1" {
		t.Fatalf("PaneMeta methods disagree with Info %+v", meta.Info)
	}
	if got := meta.TrackedPRs(); len(got) != 1 || got[0].Number != 42 {
		t.Fatalf("TrackedPRs() = %+v, want [42]", got)
	}
	if got := meta.TrackedIssues(); len(got) != 1 || got[0].ID != "LAB-2" {
		t.Fatalf("TrackedIssues() = %+v, want [LAB-2]", got)
	}
}

func TestPaneMetaReturnsCopiesOfTrackedRefs(t *testing.T) {
	t.Parallel()

	meta := PaneMeta{Info: proto.PaneSnapshot{
		TrackedPRs:    []proto.TrackedPR{{Number: 42}},
		TrackedIssues: []proto.TrackedIssue{{ID: "LAB-2"}},
	}}
	meta.TrackedPRs()[0].Number = 0
	meta.TrackedIssues()[0].ID = ""

	if meta.Info.TrackedPRs[0].Number != 42 || meta.Info.TrackedIssues[0].ID != "LAB-2" {
		t.Fatalf("mutating returned refs changed Info: %+v %+v", meta.Info.TrackedPRs, meta.Info.TrackedIssues)
	}
}

func TestPaneMetaZeroValue(t *testing.T) {
	t.Parallel()

	var meta PaneMeta
	if meta.Issue() != "" || meta.TrackedPRs() != nil || meta.TrackedIssues() != nil || meta.Idle() || meta.IsLead() {
		t.Fatalf("zero PaneMeta = issue %q prs %v issues %v idle %v lead %v, want empty",
			meta.Issue(), meta.TrackedPRs(), meta.TrackedIssues(), meta.Idle(), meta.IsLead())
	}
}
