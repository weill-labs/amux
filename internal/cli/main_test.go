package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weill-labs/amux/internal/checkpoint"
)

func TestParseSpawnCommandArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		args        []string
		wantCmd     string
		wantArgs    []string
		wantErrText string
	}{
		{name: "default spawn", args: nil, wantCmd: "spawn", wantArgs: []string{}},
		{name: "focused spawn", args: []string{"--focus"}, wantCmd: "spawn", wantArgs: []string{"--focus"}},
		{name: "auto spawn", args: []string{"--auto"}, wantCmd: "spawn", wantArgs: []string{"--auto"}},
		{name: "auto spawn in named window", args: []string{"--auto", "--window", "logs"}, wantCmd: "spawn", wantArgs: []string{"--window", "logs", "--auto"}},
		{name: "auto spawn at pane uses window hint", args: []string{"--auto", "--at", "pane-1"}, wantCmd: "spawn", wantArgs: []string{"--at", "pane-1", "--auto"}},
		{name: "targeted spawn at pane", args: []string{"--at", "pane-1"}, wantCmd: "spawn", wantArgs: []string{"--at", "pane-1"}},
		{name: "targeted spawn in named window", args: []string{"--window", "logs"}, wantCmd: "spawn", wantArgs: []string{"--window", "logs"}},
		{name: "targeted spawn active vertical", args: []string{"--vertical"}, wantCmd: "spawn", wantArgs: []string{"--vertical"}},
		{name: "targeted spawn root vertical", args: []string{"--at", "pane-1", "--root", "--vertical"}, wantCmd: "spawn", wantArgs: []string{"--at", "pane-1", "--root", "--vertical"}},
		{name: "targeted spawn with metadata", args: []string{"--at", "pane-1", "--task", "build", "--color", "blue"}, wantCmd: "spawn", wantArgs: []string{"--at", "pane-1", "--task", "build", "--color", "blue"}},
		{name: "conflicting directions", args: []string{"--vertical", "--horizontal"}, wantErrText: spawnUsage},
		{name: "auto conflicts with explicit placement", args: []string{"--auto", "--vertical"}, wantErrText: spawnUsage},
		{name: "window conflicts with explicit pane target", args: []string{"--window", "logs", "--at", "pane-1"}, wantErrText: spawnUsage},
		{name: "spiral rejected", args: []string{"--spiral"}, wantErrText: spawnUsage},
		{name: "missing at value", args: []string{"--at"}, wantErrText: spawnUsage},
		{name: "missing window value", args: []string{"--window"}, wantErrText: spawnUsage},
		{name: "missing name value", args: []string{"--name"}, wantErrText: spawnUsage},
		{name: "missing task value", args: []string{"--task"}, wantErrText: spawnUsage},
		{name: "missing color value", args: []string{"--color"}, wantErrText: spawnUsage},
		{name: "remote attach rejected", args: []string{"--attach", "amux://host/main/pane/name/pane-1"}, wantErrText: spawnUsage},
		{name: "unknown arg", args: []string{"pane-1"}, wantErrText: spawnUsage},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotCmd, gotArgs, err := ParseSpawnCommandArgs(tt.args)
			if tt.wantErrText != "" {
				if err == nil {
					t.Fatalf("ParseSpawnCommandArgs(%v): expected error containing %q", tt.args, tt.wantErrText)
				}
				if !strings.Contains(err.Error(), tt.wantErrText) {
					t.Fatalf("ParseSpawnCommandArgs(%v): error = %q, want substring %q", tt.args, err.Error(), tt.wantErrText)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSpawnCommandArgs(%v): unexpected error: %v", tt.args, err)
			}
			if gotCmd != tt.wantCmd {
				t.Fatalf("ParseSpawnCommandArgs(%v) cmd = %q, want %q", tt.args, gotCmd, tt.wantCmd)
			}
			if !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Fatalf("ParseSpawnCommandArgs(%v) args = %v, want %v", tt.args, gotArgs, tt.wantArgs)
			}
		})
	}
}

func TestParseLogArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		wantCmd  string
		wantArgs []string
		wantErr  string
	}{
		{name: "clients", args: []string{"clients"}, wantCmd: "connection-log"},
		{name: "panes", args: []string{"panes"}, wantCmd: "pane-log"},
		{name: "missing args", wantErr: logUsage},
		{name: "unknown scope", args: []string{"sessions"}, wantErr: logUsage},
		{name: "extra args", args: []string{"clients", "extra"}, wantErr: logUsage},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotCmd, gotArgs, err := ParseLogArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ParseLogArgs(%v) error = %v, want %q", tt.args, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseLogArgs(%v): %v", tt.args, err)
			}
			if gotCmd != tt.wantCmd || !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Fatalf("ParseLogArgs(%v) = (%q, %v), want (%q, %v)", tt.args, gotCmd, gotArgs, tt.wantCmd, tt.wantArgs)
			}
		})
	}
}

func TestResolveSessionName(t *testing.T) {
	tests := []struct {
		name        string
		explicit    string
		explicitSet bool
		envSession  string
		want        string
	}{
		{name: "default when unset", want: DefaultSessionName},
		{name: "use AMUX_SESSION when flag omitted", envSession: "current-session", want: "current-session"},
		{name: "explicit session without env", explicit: "other-session", explicitSet: true, want: "other-session"},
		{name: "explicit session beats AMUX_SESSION", explicit: "other-session", explicitSet: true, envSession: "current-session", want: "other-session"},
		{name: "explicit empty session still beats AMUX_SESSION", explicit: "", explicitSet: true, envSession: "current-session", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AMUX_SESSION", tt.envSession)

			if got := ResolveSessionName(tt.explicit, tt.explicitSet); got != tt.want {
				t.Fatalf("ResolveSessionName(%q, %t) = %q, want %q", tt.explicit, tt.explicitSet, got, tt.want)
			}
		})
	}
}

func TestDefaultSessionNameValue(t *testing.T) {
	t.Parallel()

	if DefaultSessionName != "main" {
		t.Fatalf("DefaultSessionName = %q, want %q", DefaultSessionName, "main")
	}
}

func TestBuildVersionIncludesCheckpointVersion(t *testing.T) {
	t.Parallel()

	got := buildVersion("")
	want := "checkpoint v" + strconv.Itoa(checkpoint.ServerCheckpointVersion)
	if !strings.Contains(got, want) {
		t.Fatalf("buildVersion(\"\") = %q, want substring %q", got, want)
	}
}

func TestWriteVersionOutputJSON(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := writeVersionOutput("", "", &out, []string{"--json"}); err != nil {
		t.Fatalf("writeVersionOutput(\"\", --json): %v", err)
	}

	var info struct {
		Build             string `json:"build"`
		CheckpointVersion int    `json:"checkpoint_version"`
	}
	if err := json.Unmarshal(out.Bytes(), &info); err != nil {
		t.Fatalf("json.Unmarshal(version output): %v\nraw:\n%s", err, out.String())
	}
	if info.Build == "" {
		t.Fatal("version json build = empty, want build identifier")
	}
	if info.CheckpointVersion != checkpoint.ServerCheckpointVersion {
		t.Fatalf("checkpoint_version = %d, want %d", info.CheckpointVersion, checkpoint.ServerCheckpointVersion)
	}
}

func TestWriteVersionOutputHash(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer
	if err := writeVersionOutput("", "", &out, []string{"--hash"}); err != nil {
		t.Fatalf("writeVersionOutput(\"\", --hash): %v", err)
	}

	if got := strings.TrimSpace(out.String()); got != buildHash("") {
		t.Fatalf("hash output = %q, want %q", got, buildHash(""))
	}
}

func TestResolveInvocationSession(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		envSession string
		wantName   string
		wantArgs   []string
	}{
		{name: "default when unset", args: []string{"status"}, wantName: DefaultSessionName, wantArgs: []string{"status"}},
		{name: "uses AMUX_SESSION when flag omitted", args: []string{"status"}, envSession: "current-session", wantName: "current-session", wantArgs: []string{"status"}},
		{name: "strips explicit session flag", args: []string{"-s", "other-session", "status"}, envSession: "current-session", wantName: "other-session", wantArgs: []string{"status"}},
		{name: "strips explicit session flag from middle", args: []string{"events", "-s", "other-session", "--no-reconnect"}, wantName: "other-session", wantArgs: []string{"events", "--no-reconnect"}},
		{name: "keeps -s inside send-keys payload", args: []string{"send-keys", "pane-1", "ls", "Space", "-s", "Enter"}, envSession: "current-session", wantName: "current-session", wantArgs: []string{"send-keys", "pane-1", "ls", "Space", "-s", "Enter"}},
		{name: "keeps -s inside broadcast payload", args: []string{"broadcast", "--panes", "pane-1", "-s", "Enter"}, envSession: "current-session", wantName: "current-session", wantArgs: []string{"broadcast", "--panes", "pane-1", "-s", "Enter"}},
		{name: "session flag before send-keys still applies", args: []string{"-s", "other-session", "send-keys", "pane-1", "-s", "Enter"}, envSession: "current-session", wantName: "other-session", wantArgs: []string{"send-keys", "pane-1", "-s", "Enter"}},
		{name: "trailing -s without value is left alone", args: []string{"list", "-s"}, wantName: DefaultSessionName, wantArgs: []string{"list", "-s"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AMUX_SESSION", tt.envSession)

			gotName, gotArgs := ResolveInvocationSession(tt.args)
			if gotName != tt.wantName {
				t.Fatalf("ResolveInvocationSession(%v) session = %q, want %q", tt.args, gotName, tt.wantName)
			}
			if !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Fatalf("ResolveInvocationSession(%v) args = %v, want %v", tt.args, gotArgs, tt.wantArgs)
			}
		})
	}
}

func TestMaybePrintKeyCommandUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		args         []string
		usage        string
		minArgs      int
		wantHandled  bool
		wantExitCode int
		wantStdout   string
		wantStderr   string
	}{
		{
			name:         "send-keys long help after pane",
			args:         []string{"pane-1", "--help"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  true,
			wantExitCode: 0,
			wantStdout:   sendKeysUsage + "\n",
		},
		{
			name:         "send-keys short help after flag scan",
			args:         []string{"pane-1", "--hex", "-h"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  true,
			wantExitCode: 0,
			wantStdout:   sendKeysUsage + "\n",
		},
		{
			name:         "send-keys help before target",
			args:         []string{"--help"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  true,
			wantExitCode: 0,
			wantStdout:   sendKeysUsage + "\n",
		},
		{
			name:         "send-keys help after window target and valued flag",
			args:         []string{"--window", "main", "--via", "client", "-h"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  true,
			wantExitCode: 0,
			wantStdout:   sendKeysUsage + "\n",
		},
		{
			name:         "send-keys short help inside key payload is sent",
			args:         []string{"pane-1", "ls", "Space", "-h", "Enter"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  false,
			wantExitCode: 0,
		},
		{
			name:         "send-keys long help inside key payload is sent",
			args:         []string{"pane-1", "--hex", "6162", "--help"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  false,
			wantExitCode: 0,
		},
		{
			name:         "send-keys no args usage error",
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  true,
			wantExitCode: 1,
			wantStderr:   sendKeysUsage + "\n",
		},
		{
			name:         "send-keys usage error",
			args:         []string{"pane-1"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  true,
			wantExitCode: 1,
			wantStderr:   sendKeysUsage + "\n",
		},
		{
			name:         "send-keys dispatch with flags and keys",
			args:         []string{"pane-1", "--hex", "6162"},
			usage:        sendKeysUsage,
			minArgs:      2,
			wantHandled:  false,
			wantExitCode: 0,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer
			var stderr bytes.Buffer

			handled, exitCode := MaybePrintKeyCommandUsage(&stdout, &stderr, tt.args, tt.usage, tt.minArgs)
			if handled != tt.wantHandled {
				t.Fatalf("handled = %t, want %t", handled, tt.wantHandled)
			}
			if exitCode != tt.wantExitCode {
				t.Fatalf("exitCode = %d, want %d", exitCode, tt.wantExitCode)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Fatalf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := stderr.String(); got != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}

func TestMaybePrintSendKeysUsageRequiresWindowKeys(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer
	var stderr bytes.Buffer

	handled, exitCode := MaybePrintSendKeysUsage(&stdout, &stderr, []string{"--window", "main"})
	if !handled {
		t.Fatal("handled = false, want true")
	}
	if exitCode != 1 {
		t.Fatalf("exitCode = %d, want 1", exitCode)
	}
	if got := stdout.String(); got != "" {
		t.Fatalf("stdout = %q, want empty", got)
	}
	if got := stderr.String(); got != sendKeysUsage+"\n" {
		t.Fatalf("stderr = %q, want %q", got, sendKeysUsage+"\n")
	}
}

func TestParseSwapArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		wantCmd  string
		wantArgs []string
		wantErr  string
	}{
		{name: "forward", args: []string{"forward"}, wantCmd: "swap", wantArgs: []string{"forward"}},
		{name: "pair", args: []string{"pane-1", "pane-2"}, wantCmd: "swap", wantArgs: []string{"pane-1", "pane-2"}},
		{name: "tree", args: []string{"pane-1", "pane-2", "--tree"}, wantCmd: "swap-tree", wantArgs: []string{"pane-1", "pane-2"}},
		{name: "missing args", args: nil, wantErr: swapUsage},
		{name: "duplicate tree flag", args: []string{"pane-1", "--tree", "--tree", "pane-2"}, wantErr: swapUsage},
		{name: "tree needs two panes", args: []string{"pane-1", "--tree"}, wantErr: swapUsage},
		{name: "too many panes without tree", args: []string{"pane-1", "pane-2", "pane-3"}, wantErr: swapUsage},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotCmd, gotArgs, err := ParseSwapArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseSwapArgs(%v) error = %v, want %q", tt.args, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseSwapArgs(%v): %v", tt.args, err)
			}
			if gotCmd != tt.wantCmd || !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Fatalf("parseSwapArgs(%v) = (%q, %v), want (%q, %v)", tt.args, gotCmd, gotArgs, tt.wantCmd, tt.wantArgs)
			}
		})
	}
}

func TestParseMoveArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		wantCmd  string
		wantArgs []string
		wantErr  string
	}{
		{name: "up", args: []string{"pane-1", "up"}, wantCmd: "move-up", wantArgs: []string{"pane-1"}},
		{name: "down", args: []string{"pane-1", "down"}, wantCmd: "move-down", wantArgs: []string{"pane-1"}},
		{name: "before", args: []string{"pane-1", "--before", "pane-2"}, wantCmd: "move", wantArgs: []string{"pane-1", "--before", "pane-2"}},
		{name: "to column", args: []string{"pane-1", "--to-column", "pane-2"}, wantCmd: "move-to", wantArgs: []string{"pane-1", "pane-2"}},
		{name: "missing args", args: []string{"pane-1"}, wantErr: moveUsage},
		{name: "to window", args: []string{"pane-1", "--to-window", "logs"}, wantCmd: "move-to-window", wantArgs: []string{"pane-1", "logs"}},
		{name: "to window auto", args: []string{"pane-1", "--to-window", "2", "--auto"}, wantCmd: "move-to-window", wantArgs: []string{"pane-1", "2", "--auto"}},
		{name: "auto before to window", args: []string{"pane-1", "--auto", "--to-window", "2"}, wantCmd: "move-to-window", wantArgs: []string{"pane-1", "2", "--auto"}},
		{name: "to window without a window", args: []string{"pane-1", "--to-window"}, wantErr: moveUsage},
		{name: "to window followed by auto", args: []string{"pane-1", "--to-window", "--auto"}, wantErr: moveUsage},
		{name: "to window empty", args: []string{"pane-1", "--to-window", ""}, wantErr: moveUsage},
		{name: "to window twice", args: []string{"pane-1", "--to-window", "2", "--to-window", "3"}, wantErr: moveUsage},
		{name: "auto alone", args: []string{"pane-1", "--auto"}, wantErr: moveUsage},
		{name: "auto with another placement", args: []string{"pane-1", "--before", "pane-2", "--auto"}, wantErr: moveUsage},
		{name: "to window with another placement", args: []string{"pane-1", "--to-window", "2", "--to-column", "pane-2"}, wantErr: moveUsage},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotCmd, gotArgs, err := ParseMoveArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseMoveArgs(%v) error = %v, want %q", tt.args, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMoveArgs(%v): %v", tt.args, err)
			}
			if gotCmd != tt.wantCmd || !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Fatalf("parseMoveArgs(%v) = (%q, %v), want (%q, %v)", tt.args, gotCmd, gotArgs, tt.wantCmd, tt.wantArgs)
			}
		})
	}
}

func TestParseLeadArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		args     []string
		wantCmd  string
		wantArgs []string
		wantErr  string
	}{
		{name: "default", wantCmd: "set-lead"},
		{name: "target pane", args: []string{"pane-1"}, wantCmd: "set-lead", wantArgs: []string{"pane-1"}},
		{name: "clear", args: []string{"--clear"}, wantCmd: "unset-lead"},
		{name: "invalid", args: []string{"--toggle"}, wantErr: leadUsage},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			gotCmd, gotArgs, err := ParseLeadArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("parseLeadArgs(%v) error = %v, want %q", tt.args, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseLeadArgs(%v): %v", tt.args, err)
			}
			if gotCmd != tt.wantCmd || !reflect.DeepEqual(gotArgs, tt.wantArgs) {
				t.Fatalf("parseLeadArgs(%v) = (%q, %v), want (%q, %v)", tt.args, gotCmd, gotArgs, tt.wantCmd, tt.wantArgs)
			}
		})
	}
}

func TestValidateMetaArgs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "set", args: []string{"set", "pane-1", "task=build"}},
		{name: "get", args: []string{"get", "pane-1"}},
		{name: "rm", args: []string{"rm", "pane-1", "issue"}},
		{name: "missing", wantErr: metaUsage},
		{name: "unknown", args: []string{"sync"}, wantErr: metaUsage},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := ValidateMetaArgs(tt.args)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("validateMetaArgs(%v) error = %v, want %q", tt.args, err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateMetaArgs(%v): %v", tt.args, err)
			}
		})
	}
}

func TestMaybePrintCommandHelp(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name        string
		args        []string
		wantHandled bool
		wantStdout  string
	}{
		{
			name:        "recognized long help as first arg",
			args:        []string{"new-window", "--help"},
			wantHandled: true,
			wantStdout:  "usage: amux new-window [--name NAME]\n",
		},
		{
			name:        "recognized short help as first arg",
			args:        []string{"status", "-h"},
			wantHandled: true,
			wantStdout:  "usage: amux status\n",
		},
		{
			name:        "equalize long help as first arg",
			args:        []string{"equalize", "--help"},
			wantHandled: true,
			wantStdout:  "usage: amux equalize [--vertical|--all]\n",
		},
		{
			name:        "debug long help as first arg",
			args:        []string{"debug", "--help"},
			wantHandled: true,
			wantStdout:  debugUsage + "\n",
		},
		{
			name:        "wait long help reflects idle rename",
			args:        []string{"wait", "--help"},
			wantHandled: true,
			wantStdout:  "usage: amux wait <idle|busy|exited|ready|content|layout|clipboard|checkpoint|ui> ...\n",
		},
		{
			name:        "last-window help",
			args:        []string{"last-window", "--help"},
			wantHandled: true,
			wantStdout:  "usage: amux last-window\n",
		},
		{
			name:        "close-window help",
			args:        []string{"close-window", "--help"},
			wantHandled: true,
			wantStdout:  "usage: amux close-window\n",
		},
		{
			name:        "rename help",
			args:        []string{"rename", "--help"},
			wantHandled: true,
			wantStdout:  "usage: amux rename <pane> <new-name>\n",
		},
		{
			name:        "help after command args stays unhandled",
			args:        []string{"send-keys", "pane-1", "--help"},
			wantHandled: false,
		},
		{
			name:        "unknown command stays unhandled",
			args:        []string{"unknown", "--help"},
			wantHandled: false,
		},
		{
			name:        "missing help flag stays unhandled",
			args:        []string{"rotate", "--reverse"},
			wantHandled: false,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var stdout bytes.Buffer

			handled := MaybePrintCommandHelp(&stdout, tt.args)
			if handled != tt.wantHandled {
				t.Fatalf("handled = %t, want %t", handled, tt.wantHandled)
			}
			if got := stdout.String(); got != tt.wantStdout {
				t.Fatalf("stdout = %q, want %q", got, tt.wantStdout)
			}
		})
	}
}

func TestPrintUsageOmitsDelegate(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	WriteUsage(&buf)

	if strings.Contains(buf.String(), "amux [-s session] delegate <pane>") {
		t.Fatalf("printUsage should omit delegate:\n%s", buf.String())
	}
}

func TestPrintUsageIncludesCloseWindowKeybinding(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	WriteUsage(&buf)

	if !strings.Contains(buf.String(), "Ctrl-a X                           Close active window") {
		t.Fatalf("printUsage should include close-window keybinding:\n%s", buf.String())
	}
}

func TestRunMainDefaultSession(t *testing.T) {
	t.Run("attaches to resolved session", func(t *testing.T) {
		t.Setenv("AMUX_CHECKPOINT", "")

		h := newCLIRuntimeHarness()
		if exitCode := RunWithRuntime(nil, h.runtime()); exitCode != 0 {
			t.Fatalf("RunWithRuntime() exit = %d, want 0", exitCode)
		}

		wantSession := ResolveSessionName("", false)
		want := []cliCall{
			{kind: "check-nesting", session: wantSession},
			{kind: "attach", session: wantSession},
		}
		if !reflect.DeepEqual(h.calls, want) {
			t.Fatalf("calls = %#v, want %#v", h.calls, want)
		}
	})
}

func TestRunMainDispatchesCommands(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		env        map[string]string
		wantExit   int
		wantCalls  []cliCall
		wantStdout string
		wantStderr string
	}{
		{
			name:     "checkpoint env starts server",
			env:      map[string]string{"AMUX_CHECKPOINT": "/tmp/checkpoint"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "run-server", session: resolvedSessionMarker},
			},
		},
		{
			name:     "checkpoint env keeps the _server session name",
			args:     []string{"_server", "work"},
			env:      map[string]string{"AMUX_CHECKPOINT": "/tmp/checkpoint"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "run-server", session: "work"},
			},
		},
		{
			name:     "_server passes its test flags to the server",
			args:     []string{"_server", "work", "--idle-settle", "500ms", "--checkpoint-debounce=50ms", "--no-meta-refresh", "--reload-gate", "/tmp/gate"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "run-server", session: "work", serverOpts: ServerOptions{
					IdleSettle:         500 * time.Millisecond,
					CheckpointDebounce: 50 * time.Millisecond,
					NoMetaRefresh:      true,
					ReloadGate:         "/tmp/gate",
				}},
			},
		},
		{
			name:     "_server without a name runs the resolved session",
			args:     []string{"_server", "--no-meta-refresh"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "run-server", session: resolvedSessionMarker, serverOpts: ServerOptions{NoMetaRefresh: true}},
			},
		},
		{
			name:       "_server rejects an unknown flag",
			args:       []string{"_server", "work", "--bogus"},
			wantExit:   1,
			wantStderr: "amux _server: flag provided but not defined: -bogus\n",
		},
		{
			name:     "send-keys forwards -h and -s inside the key payload",
			args:     []string{"send-keys", "pane-1", "ls", "Space", "-h", "-s", "Enter"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-command", session: resolvedSessionMarker, cmd: "send-keys", args: []string{"pane-1", "ls", "Space", "-h", "-s", "Enter"}},
			},
		},
		{
			name:     "session flag after a structured subcommand still applies",
			args:     []string{"list", "-s", "other-session"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-command", session: "other-session", cmd: "list"},
			},
		},
		{
			name:       "version dispatch",
			args:       []string{"version", "--hash"},
			wantExit:   0,
			wantStdout: "version\n",
			wantCalls: []cliCall{
				{kind: "version", args: []string{"--hash"}},
			},
		},
		{
			name:       "version long flag dispatch",
			args:       []string{"--version"},
			wantExit:   0,
			wantStdout: "version\n",
			wantCalls: []cliCall{
				{kind: "version"},
			},
		},
		{
			name:       "version short flag dispatch",
			args:       []string{"-V"},
			wantExit:   0,
			wantStdout: "version\n",
			wantCalls: []cliCall{
				{kind: "version"},
			},
		},
		{
			name:     "spawn focus dispatches parsed command",
			args:     []string{"spawn", "--focus"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-command", session: resolvedSessionMarker, cmd: "spawn", args: []string{"--focus"}},
			},
		},
		{
			name:     "window command honors explicit session",
			args:     []string{"-s", "demo", "select-window", "2"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-command", session: "demo", cmd: "select-window", args: []string{"2"}},
			},
		},
		{
			name:     "last-window dispatches through server",
			args:     []string{"last-window"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-command", session: resolvedSessionMarker, cmd: "last-window"},
			},
		},
		{
			name:     "close-window dispatches through server",
			args:     []string{"close-window"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-command", session: resolvedSessionMarker, cmd: "close-window"},
			},
		},
		{
			name:     "rename dispatches through server",
			args:     []string{"rename", "pane-1", "logs"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-command", session: resolvedSessionMarker, cmd: "rename", args: []string{"pane-1", "logs"}},
			},
		},
		{
			name:     "events command uses streaming runner",
			args:     []string{"events", "--no-reconnect"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "events", session: resolvedSessionMarker, args: []string{"--no-reconnect"}},
			},
		},
		{
			name:     "debug command uses dedicated runner",
			args:     []string{"debug", "goroutines"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "debug", session: resolvedSessionMarker, args: []string{"goroutines"}},
			},
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("AMUX_CHECKPOINT", "")
			for key, value := range tt.env {
				t.Setenv(key, value)
			}

			h := newCLIRuntimeHarness()
			if exitCode := RunWithRuntime(tt.args, h.runtime()); exitCode != tt.wantExit {
				t.Fatalf("RunWithRuntime(%v) exit = %d, want %d", tt.args, exitCode, tt.wantExit)
			}
			wantCalls := resolveTestSessions(tt.wantCalls)
			if !reflect.DeepEqual(h.calls, wantCalls) {
				t.Fatalf("calls = %#v, want %#v", h.calls, wantCalls)
			}
			if got := h.stdout.String(); got != tt.wantStdout {
				t.Fatalf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := h.stderr.String(); got != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}

func TestRunMainHelpAndUsageErrors(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		args           []string
		wantExit       int
		wantUsageCalls int
		wantStderr     string
	}{
		{
			name:           "help command prints usage",
			args:           []string{"help"},
			wantExit:       0,
			wantUsageCalls: 1,
		},
		{
			name:           "unknown command prints usage and error",
			args:           []string{"bogus"},
			wantExit:       1,
			wantUsageCalls: 1,
			wantStderr:     "amux: unknown command \"bogus\"\n",
		},
		{
			name:           "removed dashboard alias is unknown",
			args:           []string{"dashboard"},
			wantExit:       1,
			wantUsageCalls: 1,
			wantStderr:     "amux: unknown command \"dashboard\"\n",
		},
		{
			name:           "capture-pane suggests capture",
			args:           []string{"capture-pane"},
			wantExit:       1,
			wantUsageCalls: 1,
			wantStderr:     "amux: unknown command \"capture-pane\"\ndid you mean `amux capture`?\n",
		},
		{
			name:           "pipe-pane suggests capture",
			args:           []string{"pipe-pane"},
			wantExit:       1,
			wantUsageCalls: 1,
			wantStderr:     "amux: unknown command \"pipe-pane\"\ndid you mean `amux capture`?\n",
		},
		{
			name:           "pane suggests capture",
			args:           []string{"pane"},
			wantExit:       1,
			wantUsageCalls: 1,
			wantStderr:     "amux: unknown command \"pane\"\ndid you mean `amux capture`?\n",
		},
		{
			name:       "send-keys usage error stays in dispatch layer",
			args:       []string{"send-keys", "pane-1"},
			wantExit:   1,
			wantStderr: sendKeysUsage + "\n",
		},
		{
			name:       "send-keys window usage error stays in dispatch layer",
			args:       []string{"send-keys", "--window", "main"},
			wantExit:   1,
			wantStderr: sendKeysUsage + "\n",
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newCLIRuntimeHarness()
			if exitCode := RunWithRuntime(tt.args, h.runtime()); exitCode != tt.wantExit {
				t.Fatalf("RunWithRuntime(%v) exit = %d, want %d", tt.args, exitCode, tt.wantExit)
			}
			if h.usageCalls != tt.wantUsageCalls {
				t.Fatalf("usageCalls = %d, want %d", h.usageCalls, tt.wantUsageCalls)
			}
			if got := h.stderr.String(); got != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}

type cliCall struct {
	kind       string
	session    string
	cmd        string
	args       []string
	serverOpts ServerOptions
}

const resolvedSessionMarker = "__resolved_session__"

type cliRuntimeHarness struct {
	stdout     bytes.Buffer
	stderr     bytes.Buffer
	usageCalls int
	calls      []cliCall
	// serverDown makes ServerRunning report no server.
	serverDown bool
	// stopErr is what WaitServerStopped returns.
	stopErr error
}

func newCLIRuntimeHarness() *cliRuntimeHarness {
	return &cliRuntimeHarness{}
}

func resolveTestSessions(calls []cliCall) []cliCall {
	if len(calls) == 0 {
		return nil
	}
	resolved := ResolveSessionName("", false)
	out := make([]cliCall, len(calls))
	for i, call := range calls {
		out[i] = call
		if out[i].session == resolvedSessionMarker {
			out[i].session = resolved
		}
	}
	return out
}

func (h *cliRuntimeHarness) runtime() Runtime {
	return Runtime{
		Stdout: &h.stdout,
		Stderr: &h.stderr,
		AttachSession: func(sessionName string) error {
			h.calls = append(h.calls, cliCall{kind: "attach", session: sessionName})
			return nil
		},
		WriteVersionOutput: func(w io.Writer, args []string) error {
			h.calls = append(h.calls, cliCall{kind: "version", args: append([]string(nil), args...)})
			_, err := io.WriteString(w, "version\n")
			return err
		},
		InstallTerminfo: func() error {
			h.calls = append(h.calls, cliCall{kind: "install-terminfo"})
			return nil
		},
		RunDebugCommand: func(sessionName string, args []string) {
			h.calls = append(h.calls, cliCall{
				kind:    "debug",
				session: sessionName,
				args:    append([]string(nil), args...),
			})
		},
		RunServer: func(sessionName string, opts ServerOptions) {
			h.calls = append(h.calls, cliCall{kind: "run-server", session: sessionName, serverOpts: opts})
		},
		RunServerCommand: func(sessionName, cmdName string, args []string) {
			h.calls = append(h.calls, cliCall{
				kind:    "server-command",
				session: sessionName,
				cmd:     cmdName,
				args:    append([]string(nil), args...),
			})
		},
		ServerRunning: func(sessionName string) bool {
			h.calls = append(h.calls, cliCall{kind: "server-running", session: sessionName})
			return !h.serverDown
		},
		WaitServerStopped: func(sessionName string) error {
			h.calls = append(h.calls, cliCall{kind: "wait-stopped", session: sessionName})
			return h.stopErr
		},
		RunEventsCommand: func(sessionName string, args []string) {
			h.calls = append(h.calls, cliCall{
				kind:    "events",
				session: sessionName,
				args:    append([]string(nil), args...),
			})
		},
		CheckNesting: func(sessionName string) {
			h.calls = append(h.calls, cliCall{kind: "check-nesting", session: sessionName})
		},
		PrintUsage: func() {
			h.usageCalls++
		},
	}
}

func TestWriteVersionOutputReportsReleaseVersion(t *testing.T) {
	t.Parallel()

	checkpointSuffix := " (checkpoint v" + strconv.Itoa(checkpoint.ServerCheckpointVersion) + ")\n"
	tests := []struct {
		name     string
		version  string
		args     []string
		want     string
		wantJSON string
	}{
		{name: "release tag", version: "0.6.0", want: "amux 0.6.0 build: abc1234" + checkpointSuffix},
		{name: "leading v dropped", version: "v0.6.0", want: "amux 0.6.0 build: abc1234" + checkpointSuffix},
		{name: "describe output from install.sh", version: "v0.5.0-12-gabc1234", want: "amux 0.5.0-12-gabc1234 build: abc1234" + checkpointSuffix},
		{name: "unstamped build keeps the old line", version: "", want: "amux build: abc1234" + checkpointSuffix},
		{name: "json carries the version", version: "v0.6.0", args: []string{"--json"}, wantJSON: "0.6.0"},
		{name: "json omits an unstamped version", version: "", args: []string{"--json"}, wantJSON: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			if err := writeVersionOutput(tt.version, "abc1234", &out, tt.args); err != nil {
				t.Fatalf("writeVersionOutput: %v", err)
			}
			if tt.args == nil {
				if out.String() != tt.want {
					t.Fatalf("version output = %q, want %q", out.String(), tt.want)
				}
				return
			}
			var info struct {
				Version *string `json:"version"`
			}
			if err := json.Unmarshal(out.Bytes(), &info); err != nil {
				t.Fatalf("json.Unmarshal: %v\n%s", err, out.String())
			}
			got := ""
			if info.Version != nil {
				got = *info.Version
			}
			if got != tt.wantJSON || (tt.wantJSON == "" && info.Version != nil) {
				t.Fatalf("json version = %v, want %q (absent when empty)\n%s", info.Version, tt.wantJSON, out.String())
			}
		})
	}
}

func TestRunMainStopServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		args       []string
		serverDown bool
		stopErr    error
		wantExit   int
		wantCalls  []cliCall
		wantStdout string
		wantStderr string
	}{
		{
			name:     "stops the session and waits for the server to exit",
			args:     []string{"-s", "work", "kill-server"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-running", session: "work"},
				{kind: "server-command", session: "work", cmd: "kill-server", args: []string{}},
				{kind: "wait-stopped", session: "work"},
			},
		},
		{
			name:     "forwards --force",
			args:     []string{"-s", "work", "kill-server", "--force"},
			wantExit: 0,
			wantCalls: []cliCall{
				{kind: "server-running", session: "work"},
				{kind: "server-command", session: "work", cmd: "kill-server", args: []string{"--force"}},
				{kind: "wait-stopped", session: "work"},
			},
		},
		{
			name:       "no server running",
			args:       []string{"-s", "work", "kill-server"},
			serverDown: true,
			wantExit:   1,
			wantCalls:  []cliCall{{kind: "server-running", session: "work"}},
			wantStderr: "amux kill-server: no server running for session \"work\"\n",
		},
		{
			name:     "server does not stop in time",
			args:     []string{"-s", "work", "kill-server"},
			stopErr:  errors.New(`server for session "work" still running after 30s`),
			wantExit: 1,
			wantCalls: []cliCall{
				{kind: "server-running", session: "work"},
				{kind: "server-command", session: "work", cmd: "kill-server", args: []string{}},
				{kind: "wait-stopped", session: "work"},
			},
			wantStderr: "amux kill-server: server for session \"work\" still running after 30s\n",
		},
		{
			name:       "unknown argument",
			args:       []string{"-s", "work", "kill-server", "now"},
			wantExit:   1,
			wantStderr: stopServerUsage + "\n",
		},
		{
			name:       "help",
			args:       []string{"kill-server", "--help"},
			wantExit:   0,
			wantStdout: stopServerUsage + "\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := newCLIRuntimeHarness()
			h.serverDown = tt.serverDown
			h.stopErr = tt.stopErr
			if exit := RunWithRuntime(tt.args, h.runtime()); exit != tt.wantExit {
				t.Fatalf("exit = %d, want %d\nstderr: %s", exit, tt.wantExit, h.stderr.String())
			}
			calls := h.calls
			for i := range calls {
				if calls[i].kind == "server-command" && calls[i].args == nil {
					calls[i].args = []string{}
				}
			}
			if !reflect.DeepEqual(calls, tt.wantCalls) {
				t.Fatalf("calls = %#v, want %#v", calls, tt.wantCalls)
			}
			if got := h.stdout.String(); got != tt.wantStdout {
				t.Fatalf("stdout = %q, want %q", got, tt.wantStdout)
			}
			if got := h.stderr.String(); got != tt.wantStderr {
				t.Fatalf("stderr = %q, want %q", got, tt.wantStderr)
			}
		})
	}
}
