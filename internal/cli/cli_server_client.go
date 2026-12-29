package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"time"

	"github.com/weill-labs/amux/internal/dialutil"
	"github.com/weill-labs/amux/internal/proto"
	"github.com/weill-labs/amux/internal/server"
)

func PrependReloadExecPathArg(resolve func() (string, error), args []string) []string {
	execPath, err := resolve()
	if err != nil {
		return args
	}
	return append([]string{server.ReloadServerExecPathFlag, execPath}, args...)
}

type eventsClientOptions struct {
	reconnect      bool
	initialBackoff time.Duration
	maxBackoff     time.Duration
	maxRetries     int
}

func defaultEventsClientOptions() eventsClientOptions {
	return eventsClientOptions{
		reconnect:      true,
		initialBackoff: 1 * time.Second,
		maxBackoff:     30 * time.Second,
		maxRetries:     10,
	}
}

func parseEventsClientArgs(args []string) ([]string, eventsClientOptions) {
	opts := defaultEventsClientOptions()
	serverArgs := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--no-reconnect" {
			opts.reconnect = false
			continue
		}
		serverArgs = append(serverArgs, arg)
	}

	opts.initialBackoff = overrideDurationFromEnv("AMUX_EVENTS_RECONNECT_INITIAL_BACKOFF", opts.initialBackoff)
	opts.maxBackoff = overrideDurationFromEnv("AMUX_EVENTS_RECONNECT_MAX_BACKOFF", opts.maxBackoff)
	opts.maxRetries = overridePositiveIntFromEnv("AMUX_EVENTS_RECONNECT_MAX_RETRIES", opts.maxRetries)
	if opts.maxBackoff < opts.initialBackoff {
		opts.maxBackoff = opts.initialBackoff
	}
	return serverArgs, opts
}

func overrideDurationFromEnv(name string, fallback time.Duration) time.Duration {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func overridePositiveIntFromEnv(name string, fallback int) int {
	value := os.Getenv(name)
	if value == "" {
		return fallback
	}
	n, err := strconv.Atoi(value)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func RunEventsCommand(sessionName string, args []string) {
	serverArgs, opts := parseEventsClientArgs(args)

	socket, err := connectStreamingCommand(sessionName, "events", serverArgs)
	if err != nil {
		fmt.Fprintf(os.Stderr, "amux events: %v\n", err)
		os.Exit(1)
	}

	for {
		_ = streamCommandOutput(socket, "events")
		if !opts.reconnect {
			return
		}

		emitReconnectEvent()
		socket, err = reconnectStreamingCommand(sessionName, "events", serverArgs, opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "amux events: reconnect failed after %d attempts: %v\n", opts.maxRetries, err)
			os.Exit(1)
		}
	}
}

func reconnectStreamingCommand(sessionName, cmdName string, args []string, opts eventsClientOptions) (*serverSocket, error) {
	delay := opts.initialBackoff
	var lastErr error
	for attempt := 1; attempt <= opts.maxRetries; attempt++ {
		time.Sleep(delay)

		conn, err := connectStreamingCommand(sessionName, cmdName, args)
		if err == nil {
			return conn, nil
		}
		lastErr = err

		if delay < opts.maxBackoff {
			delay *= 2
			if delay > opts.maxBackoff {
				delay = opts.maxBackoff
			}
		}
	}
	return nil, lastErr
}

func emitReconnectEvent() {
	data, err := json.Marshal(server.Event{
		Type:      reconnectEventType,
		Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return
	}
	fmt.Println(string(data))
}

type serverSocket struct {
	conn   net.Conn
	reader *proto.Reader
	writer *proto.Writer
}

func dialServer(sessionName string) (*serverSocket, error) {
	conn, err := dialutil.DialUnix(server.SocketPath(sessionName))
	if err != nil {
		return nil, fmt.Errorf("connecting to server: %w", err)
	}
	return &serverSocket{
		conn:   conn,
		reader: proto.NewReader(conn),
		writer: proto.NewWriter(conn),
	}, nil
}

func connectStreamingCommand(sessionName, cmdName string, args []string) (*serverSocket, error) {
	socket, err := dialServer(sessionName)
	if err != nil {
		return nil, err
	}

	if err := socket.writer.WriteMsg(newCommandMessage(cmdName, args)); err != nil {
		socket.conn.Close()
		return nil, err
	}
	return socket, nil
}

func emitBellMessage(msg *proto.Message) bool {
	if msg != nil && msg.Type == proto.MsgTypeBell {
		fmt.Fprint(os.Stdout, "\a")
		return true
	}
	return false
}

func streamCommandOutput(socket *serverSocket, cmdName string) error {
	defer socket.conn.Close()

	for {
		msg, err := socket.reader.ReadMsg()
		if err != nil {
			return err
		}
		if emitBellMessage(msg) {
			continue
		}
		if msg.CmdErr != "" {
			fmt.Fprintf(os.Stderr, "amux %s: %s\n", cmdName, msg.CmdErr)
			os.Exit(1)
		}
		fmt.Print(msg.CmdOutput)
	}
}

func RunServerCommand(sessionName, cmdName string, args []string) {
	if err := runServerCommandWithIO(os.Stdout, sessionName, cmdName, args); err != nil {
		fmt.Fprintf(os.Stderr, "amux %s: %v\n", cmdName, err)
		os.Exit(1)
	}
}

func runServerCommandWithIO(w io.Writer, sessionName, cmdName string, args []string) error {
	return runServerCommand(context.Background(), w, sessionName, cmdName, args, serverCommandOptions{echoBell: true})
}

// serverCommandOptions tunes how runServerCommand treats messages that
// arrive before the command result.
type serverCommandOptions struct {
	// echoBell writes a BEL to the output for each bell message; otherwise
	// bells are skipped like any other non-result message.
	echoBell bool
}

// runServerCommand sends one command to the session's server and writes its
// output to w. A ctx deadline bounds the dial and the whole exchange.
func runServerCommand(ctx context.Context, w io.Writer, sessionName, cmdName string, args []string, opts serverCommandOptions) error {
	return runServerCommandAtPath(ctx, w, server.SocketPath(sessionName), cmdName, args, opts)
}

func runServerCommandAtPath(ctx context.Context, w io.Writer, sockPath, cmdName string, args []string, opts serverCommandOptions) error {
	conn, err := dialutil.DialUnixContextWithDefault(ctx, sockPath, dialutil.DefaultDialTimeout)
	if err != nil {
		return fmt.Errorf("connecting to server: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	return exchangeServerCommand(conn, w, cmdName, args, opts)
}

// exchangeServerCommand writes the command message to conn and copies the
// first command result's output to w, returning its error if it has one.
func exchangeServerCommand(conn io.ReadWriter, w io.Writer, cmdName string, args []string, opts serverCommandOptions) error {
	if err := proto.NewWriter(conn).WriteMsg(newCommandMessage(cmdName, args)); err != nil {
		return err
	}
	reader := proto.NewReader(conn)
	for {
		reply, err := reader.ReadMsg()
		if err != nil {
			return err
		}
		if opts.echoBell && reply.Type == proto.MsgTypeBell {
			if _, err := fmt.Fprint(w, "\a"); err != nil {
				return err
			}
			continue
		}
		if reply.Type != proto.MsgTypeCmdResult {
			continue
		}
		if reply.CmdErr != "" {
			return fmt.Errorf("%s", reply.CmdErr)
		}
		_, err = io.WriteString(w, reply.CmdOutput)
		return err
	}
}

func newCommandMessage(cmdName string, args []string) *proto.Message {
	return &proto.Message{
		Type:        proto.MsgTypeCommand,
		CmdName:     cmdName,
		CmdArgs:     args,
		ActorPaneID: actorPaneIDFromEnv(),
	}
}

func actorPaneIDFromEnv() uint32 {
	raw := os.Getenv("AMUX_PANE")
	if raw == "" {
		return 0
	}
	id, err := strconv.ParseUint(raw, 10, 32)
	if err != nil {
		return 0
	}
	return uint32(id)
}
