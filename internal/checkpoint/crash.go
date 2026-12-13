package checkpoint

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/weill-labs/amux/internal/proto"
)

// CrashVersion is the newest crash checkpoint format version.
// Older JSON checkpoints remain readable when the format change is additive.
const CrashVersion = 2

// crashTimestampLayout is the session start time prefix of crash checkpoint
// filenames.
const crashTimestampLayout = "20060102-150405"

// CrashCheckpoint captures the full server state for crash recovery.
// Unlike ServerCheckpoint (gob, ephemeral, includes FDs/PIDs), this is
// JSON-encoded and persists across crashes. FDs and PIDs are omitted
// because they cannot survive a process crash.
type CrashCheckpoint struct {
	Version       int                  `json:"version"`
	SessionName   string               `json:"session_name"`
	Counter       uint32               `json:"counter"`
	WindowCounter uint32               `json:"window_counter"`
	Generation    uint64               `json:"generation"`
	Layout        proto.LayoutSnapshot `json:"layout"`
	PaneStates    []CrashPaneState     `json:"pane_states"`
	Timestamp     time.Time            `json:"timestamp"`
	PaneLog       []PaneLogEntry       `json:"pane_log,omitempty"`
}

// CrashPaneState captures one pane's state for crash recovery.
type CrashPaneState struct {
	ID           uint32         `json:"id"`
	Meta         proto.PaneMeta `json:"meta"`
	ManualBranch bool           `json:"manual_branch,omitempty"`
	Cols         int            `json:"cols"`
	Rows         int            `json:"rows"`
	History      []string       `json:"history,omitempty"`
	Screen       string         `json:"screen"`
	WasIdle      bool           `json:"was_idle,omitempty"`
	Command      string         `json:"current_command,omitempty"`
	CreatedAt    time.Time      `json:"created_at"`
	Cwd          string         `json:"cwd,omitempty"`
	// Agent is the coding agent that led the pane's foreground job, so
	// crash recovery can resume its session. Older checkpoints decode with
	// it nil.
	Agent *PaneAgent `json:"agent,omitempty"`
}

// PaneAgent records a coding agent running in a pane.
type PaneAgent struct {
	Kind      string `json:"kind"`                 // agentsession.KindClaude or KindCodex
	SessionID string `json:"session_id,omitempty"` // empty when the agent's session is unknown
	// Flags are the launch flags a resumed session keeps, such as --model:
	// no prompt, and nothing that picks a session (--resume, --continue).
	Flags []string `json:"flags,omitempty"`
}

// CrashCheckpointDir returns the directory for crash checkpoint files.
// Defaults to ~/.local/state/amux/, respects $XDG_STATE_HOME.
func CrashCheckpointDir() string {
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		return filepath.Join(xdg, "amux")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "amux")
}

// CrashCheckpointPathTimestamped returns the full path for a session's crash
// checkpoint, namespaced by the session start time.
func CrashCheckpointPathTimestamped(session string, startTime time.Time) string {
	return filepath.Join(
		CrashCheckpointDir(),
		fmt.Sprintf("%s_%s.json", startTime.Format(crashTimestampLayout), session),
	)
}

// WriteCrash atomically writes a crash checkpoint to disk.
// Uses temp file + rename for atomicity (no partial writes on crash).
func WriteCrash(cp *CrashCheckpoint, session string, startTime time.Time) error {
	dir := CrashCheckpointDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("creating checkpoint dir: %w", err)
	}

	data, err := json.Marshal(cp)
	if err != nil {
		return fmt.Errorf("encoding crash checkpoint: %w", err)
	}

	// Write to temp file in the same directory (same filesystem for atomic rename)
	tmp, err := os.CreateTemp(dir, ".crash-*.json.tmp")
	if err != nil {
		return fmt.Errorf("creating temp file: %w", err)
	}
	tmpPath := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("writing crash checkpoint: %w", err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("closing temp file: %w", err)
	}

	// Atomic rename
	dest := CrashCheckpointPathTimestamped(session, startTime)
	if err := os.Rename(tmpPath, dest); err != nil {
		os.Remove(tmpPath)
		return fmt.Errorf("renaming crash checkpoint: %w", err)
	}

	return nil
}

// ReadCrash reads and validates a crash checkpoint from the given path.
// Unlike the hot-reload Read(), this does NOT delete the file — the caller
// is responsible for calling RemoveCrashFile() after successful recovery.
func ReadCrash(path string) (*CrashCheckpoint, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("reading crash checkpoint: %w", err)
	}

	var cp CrashCheckpoint
	if err := json.Unmarshal(data, &cp); err != nil {
		return nil, fmt.Errorf("decoding crash checkpoint: %w", err)
	}

	if cp.Version <= 0 || cp.Version > CrashVersion {
		return nil, fmt.Errorf("unsupported crash checkpoint version %d (want %d or older)", cp.Version, CrashVersion)
	}

	return &cp, nil
}

// FindCrashCheckpoints returns all crash checkpoint files for the given
// session, sorted newest-first by timestamped filename.
func FindCrashCheckpoints(session string) []string {
	dir := CrashCheckpointDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if !isCrashCheckpointName(entry.Name(), session) {
			continue
		}
		paths = append(paths, filepath.Join(dir, entry.Name()))
	}
	sort.Sort(sort.Reverse(sort.StringSlice(paths)))
	return paths
}

// isCrashCheckpointName reports whether name is exactly
// "<timestamp>_<session>.json". A plain suffix match is not enough: session
// names may contain underscores, so "work" would also claim the checkpoints of
// a session named "my_work".
func isCrashCheckpointName(name, session string) bool {
	stamp, ok := strings.CutSuffix(name, "_"+session+".json")
	if !ok {
		return false
	}
	_, err := time.Parse(crashTimestampLayout, stamp)
	return err == nil
}

// RemoveCrashFile deletes the crash checkpoint file at the given path.
func RemoveCrashFile(path string) error {
	return os.Remove(path)
}
