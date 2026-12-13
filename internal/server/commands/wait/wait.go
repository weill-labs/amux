package wait

import (
	"fmt"
	"time"

	"github.com/weill-labs/amux/internal/mux"
	cmdflags "github.com/weill-labs/amux/internal/server/commands/flags"
)

func ParseWaitArgs(args []string) (afterGen uint64, afterSet bool, timeout time.Duration, err error) {
	return ParseWaitArgsWithDefault(args, 3*time.Second)
}

func ParseWaitArgsWithDefault(args []string, defaultTimeout time.Duration) (afterGen uint64, afterSet bool, timeout time.Duration, err error) {
	parsed, err := cmdflags.ParseCommandFlags(args, []cmdflags.FlagSpec{
		{Name: "--after", Type: cmdflags.FlagTypeInt},
		{Name: "--timeout", Type: cmdflags.FlagTypeDuration, Default: defaultTimeout},
	})
	if err != nil {
		return 0, false, 0, err
	}
	positionals := parsed.Positionals()
	if len(positionals) > 0 {
		return 0, false, 0, fmt.Errorf("unknown flag: %s", positionals[0])
	}
	timeout = parsed.Duration("--timeout")
	afterSet = parsed.Seen("--after")
	if afterSet {
		after := parsed.Int("--after")
		if after < 0 {
			return 0, false, 0, fmt.Errorf("invalid value for --after: %d", after)
		}
		afterGen = uint64(after)
	}
	return afterGen, afterSet, timeout, nil
}

func ParseTimeout(args []string, startIdx int, defaultTimeout time.Duration) (time.Duration, error) {
	parsed, err := cmdflags.ParseCommandFlags(args[startIdx:], []cmdflags.FlagSpec{
		{Name: "--timeout", Type: cmdflags.FlagTypeDuration, Default: defaultTimeout},
	})
	if err != nil {
		return 0, err
	}
	positionals := parsed.Positionals()
	if len(positionals) > 0 {
		return 0, fmt.Errorf("unknown flag: %s", positionals[0])
	}
	return parsed.Duration("--timeout"), nil
}

func ParseUIGenArgs(args []string) (clientID string, err error) {
	parsed, err := cmdflags.ParseCommandFlags(args, []cmdflags.FlagSpec{
		{Name: "--client", Type: cmdflags.FlagTypeString},
	})
	if err != nil {
		return "", err
	}
	positionals := parsed.Positionals()
	if len(positionals) > 0 {
		return "", fmt.Errorf("unknown flag: %s", positionals[0])
	}
	return parsed.String("--client"), nil
}

func ParseWaitUIArgs(args []string) (eventName, clientID string, afterGen uint64, afterSet bool, timeout time.Duration, err error) {
	if len(args) < 1 {
		return "", "", 0, false, 0, fmt.Errorf("usage: wait ui <event> [--client <id>] [--after N] [--timeout <duration>]")
	}
	eventName = args[0]
	parsed, err := cmdflags.ParseCommandFlags(args[1:], []cmdflags.FlagSpec{
		{Name: "--client", Type: cmdflags.FlagTypeString},
		{Name: "--after", Type: cmdflags.FlagTypeInt},
		{Name: "--timeout", Type: cmdflags.FlagTypeDuration, Default: 5 * time.Second},
	})
	if err != nil {
		return "", "", 0, false, 0, err
	}
	positionals := parsed.Positionals()
	if len(positionals) > 0 {
		return "", "", 0, false, 0, fmt.Errorf("unknown flag: %s", positionals[0])
	}
	clientID = parsed.String("--client")
	afterSet = parsed.Seen("--after")
	if afterSet {
		after := parsed.Int("--after")
		if after < 0 {
			return "", "", 0, false, 0, fmt.Errorf("invalid value for --after: %d", after)
		}
		afterGen = uint64(after)
	}
	timeout = parsed.Duration("--timeout")
	return eventName, clientID, afterGen, afterSet, timeout, nil
}

func WaitBusyForegroundProcessGroup(status mux.ForegroundJobState) int {
	if status.Idle {
		return 0
	}
	return status.ForegroundProcessGroup
}

// WaitBusyStableFor is how long one foreground process group must stay in
// front before wait busy reports the pane busy, so a short-lived job (a prompt
// hook, say) does not pass for the command being waited on.
const WaitBusyStableFor = 50 * time.Millisecond

// BusyTracker decides when a pane counts as busy for wait busy: the same
// foreground job has been seen for at least WaitBusyStableFor.
type BusyTracker struct {
	processGroup int
	since        time.Time
}

// Observe records the pane's foreground job state as seen at now and reports
// whether the pane is busy. The stability window runs from when the process
// group was first seen, not from the previous check, so how often the caller
// checks changes only how quickly the answer arrives.
func (b *BusyTracker) Observe(status mux.ForegroundJobState, now time.Time) bool {
	processGroup := WaitBusyForegroundProcessGroup(status)
	if processGroup != b.processGroup {
		b.processGroup = processGroup
		b.since = now
		return false
	}
	return processGroup != 0 && now.Sub(b.since) >= WaitBusyStableFor
}
