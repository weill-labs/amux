package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/weill-labs/amux/internal/config"
)

func TestDoctorCheckGoroutines(t *testing.T) {
	t.Parallel()

	goroutineDump := func(state string, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "goroutine %d [%s]:\nmain.worker()\n\n", i+1, state)
		}
		return b.String()
	}

	tests := []struct {
		name        string
		info        string
		dump        string
		dumpErr     error
		wantStatus  doctorStatus
		wantSummary string
		wantHint    string
	}{
		{
			name:        "undecodable info",
			info:        "not json",
			wantStatus:  doctorStatusWarn,
			wantSummary: "goroutine summary unavailable",
			wantHint:    "amux debug goroutines --summary",
		},
		{
			name:        "many goroutines without histogram",
			info:        `{"goroutines":600}`,
			dumpErr:     errors.New("dump unavailable"),
			wantStatus:  doctorStatusWarn,
			wantSummary: "600 goroutines",
			wantHint:    "600 goroutines; check `amux debug goroutines --summary` for state histogram.",
		},
		{
			name:        "many goroutines with histogram",
			info:        `{"goroutines":600}`,
			dump:        goroutineDump("running", 3),
			wantStatus:  doctorStatusWarn,
			wantSummary: "600 goroutines",
			wantHint:    "600 goroutines; check `amux debug goroutines --summary` for state histogram.",
		},
		{
			name:        "one state dominates",
			info:        `{"goroutines":300}`,
			dump:        goroutineDump("chan receive", 260),
			wantStatus:  doctorStatusWarn,
			wantSummary: "300 goroutines; chan receive=260",
			wantHint:    `260 goroutines in state "chan receive"; check ` + "`amux debug goroutines --summary`.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			state := &doctorRunState{
				deps: doctorDeps{
					configPath: func() string { return "config.toml" },
					loadConfig: func(string) (*config.Config, error) {
						return &config.Config{Debug: config.DebugConfig{Pprof: true}}, nil
					},
					discoverPprof: func(context.Context, string, *config.Config) (string, error) {
						return "/tmp/live.pprof", nil
					},
					fetchEndpoint: func(req debugEndpointRequest) ([]byte, error) {
						if req.path == "/debug/amux/info" {
							return []byte(tt.info), nil
						}
						if tt.dumpErr != nil {
							return nil, tt.dumpErr
						}
						return []byte(tt.dump), nil
					},
				},
				diagInfo: make(map[string]doctorDiagInfoResult),
			}

			got := doctorCheckGoroutines(context.Background(), state, "main")
			if got.Status != tt.wantStatus {
				t.Fatalf("status = %q, want %q (%+v)", got.Status, tt.wantStatus, got)
			}
			if got.Summary != tt.wantSummary {
				t.Fatalf("summary = %q, want %q", got.Summary, tt.wantSummary)
			}
			if !strings.Contains(got.Hint, tt.wantHint) {
				t.Fatalf("hint = %q, want substring %q", got.Hint, tt.wantHint)
			}
		})
	}
}

func TestDoctorDiagInfoReportsUndecodableBody(t *testing.T) {
	t.Parallel()

	state := &doctorRunState{
		deps: doctorDeps{
			configPath: func() string { return "config.toml" },
			loadConfig: func(string) (*config.Config, error) { return &config.Config{}, nil },
			discoverPprof: func(context.Context, string, *config.Config) (string, error) {
				return "/tmp/live.pprof", nil
			},
			fetchEndpoint: func(debugEndpointRequest) ([]byte, error) { return []byte("not json"), nil },
		},
		diagInfo: make(map[string]doctorDiagInfoResult),
	}

	got := doctorCheckDiagInfo(context.Background(), state, "main")
	if got.Status != doctorStatusWarn || !strings.Contains(got.Hint, "decoding debug info") {
		t.Fatalf("doctorCheckDiagInfo = %+v, want warn naming decoding debug info", got)
	}
}
