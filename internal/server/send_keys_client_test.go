package server

import (
	"testing"
)

func TestQuerySendKeysClient(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		clients   []*clientConn
		owner     int // index of the size owner in clients; -1 for none
		requested string
		want      string
		wantErr   string
	}{
		{
			name:    "several clients default to the size owner",
			clients: []*clientConn{{ID: "client-1"}, {ID: "client-2"}, {ID: "client-3"}},
			owner:   1,
			want:    "client-2",
		},
		{
			name:      "requested client overrides the size owner",
			clients:   []*clientConn{{ID: "client-1"}, {ID: "client-2"}},
			owner:     1,
			requested: "client-1",
			want:      "client-1",
		},
		{
			name:      "unknown requested client",
			clients:   []*clientConn{{ID: "client-1"}},
			owner:     0,
			requested: "client-9",
			wantErr:   "unknown client: client-9",
		},
		{
			name:    "no size owner among several clients",
			clients: []*clientConn{{ID: "client-1", nonInteractive: true}, {ID: "client-2", nonInteractive: true}},
			owner:   -1,
			wantErr: "multiple clients attached; specify --client (client-1, client-2)",
		},
		{
			name:    "no client attached",
			owner:   -1,
			wantErr: "no client attached",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sess := newSession("test-send-keys-client")
			stopCrashCheckpointLoop(t, sess)
			defer stopSessionBackgroundLoops(t, sess)
			mustSessionQuery(t, sess, func(sess *Session) struct{} {
				manager := sess.ensureClientManager()
				manager.setClientsForTest(tt.clients...)
				if tt.owner >= 0 {
					manager.setSizeOwnerForTest(tt.clients[tt.owner])
				}
				return struct{}{}
			})

			snap, err := querySendKeysClient(sess.context(), sess, tt.requested, "")
			if tt.wantErr != "" {
				if err == nil || err.Error() != tt.wantErr {
					t.Fatalf("error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if snap.clientID != tt.want {
				t.Fatalf("client = %q, want %q", snap.clientID, tt.want)
			}
		})
	}
}
