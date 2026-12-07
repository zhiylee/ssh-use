package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/zhiylee/ssh-use/internal/client"
	"github.com/zhiylee/ssh-use/internal/model"
	"github.com/zhiylee/ssh-use/internal/protocol"
	"github.com/zhiylee/ssh-use/internal/testutil"
)

func TestParseExecArgsSingleString(t *testing.T) {
	host, cmd, err := parseExecArgs([]string{"prod1", "--", "cd /app && git status"})
	if err != nil {
		t.Fatal(err)
	}
	if host != "prod1" || cmd != "cd /app && git status" {
		t.Fatalf("host=%q cmd=%q", host, cmd)
	}
}

func TestParseExecArgsMultipleArgs(t *testing.T) {
	_, cmd, err := parseExecArgs([]string{"prod1", "--", "docker", "logs", "--tail=100", "api service"})
	if err != nil {
		t.Fatal(err)
	}
	want := "docker logs --tail=100 'api service'"
	if cmd != want {
		t.Fatalf("cmd=%q want=%q", cmd, want)
	}
}

func TestParseExecArgsErrors(t *testing.T) {
	for _, args := range [][]string{{}, {"host"}, {"host", "--"}, {"host", "cmd"}} {
		if _, _, err := parseExecArgs(args); err == nil {
			t.Fatalf("expected error for %#v", args)
		}
	}
}

func TestShellQuote(t *testing.T) {
	tests := map[string]string{
		"abc":       "abc",
		"":          "''",
		"two words": "'two words'",
		"it's":      "'it'\\''s'",
	}
	for in, want := range tests {
		if got := shellQuote(in); got != want {
			t.Fatalf("shellQuote(%q)=%q want=%q", in, got, want)
		}
	}
}

func TestExitCodeForSSHUseError(t *testing.T) {
	tests := map[string]int{
		"approval_rejected": 126,
		"policy_blocked":    126,
		"approval_timeout":  124,
		"command_timeout":   124,
		"cancelled":         130,
		"ssh_failed":        255,
		"policy_error":      125,
		"unknown":           1,
	}
	for code, want := range tests {
		if got := exitCodeForSSHUseError(code); got != want {
			t.Fatalf("exitCodeForSSHUseError(%q)=%d want=%d", code, got, want)
		}
	}
}

func TestRunExecStreamsAndReturnsRemoteExit(t *testing.T) {
	var out, errOut bytes.Buffer
	restore := stubCLI(t, &out, &errOut)
	defer restore()
	connectFn = func() (protocol.Connection, error) {
		clientConn, serverConn := testutil.Pipe()
		go func() {
			defer serverConn.Close()
			dec := protocol.NewDecoder(serverConn)
			enc := protocol.NewEncoder(serverConn)
			var req protocol.Message
			if err := dec.Decode(&req); err != nil {
				return
			}
			_ = enc.Encode(protocol.Message{Type: "command.created", ID: "cmd"})
			_ = enc.Encode(protocol.Message{Type: "command.queued", ID: "cmd", Position: 2})
			_ = enc.Encode(protocol.Message{Type: "approval.waiting", ID: "cmd", PolicyDecision: &model.PolicyDecision{Risk: model.RiskHigh}})
			_ = enc.Encode(protocol.Message{Type: "approval.heartbeat", ID: "cmd", Elapsed: "30s", TUIConnected: true})
			_ = enc.Encode(protocol.Chunk("stdout_chunk", "cmd", 1, []byte("out")))
			_ = enc.Encode(protocol.Chunk("stderr_chunk", "cmd", 1, []byte("err")))
			code := 3
			_ = enc.Encode(protocol.Message{Type: "final", OK: true, ID: "cmd", RemoteExitCode: &code})
			_ = req
		}()
		return clientConn, nil
	}
	code := RunExec([]string{"prod", "--", "uptime"})
	if code != 3 {
		t.Fatalf("code=%d", code)
	}
	if out.String() != "out" || !strings.Contains(errOut.String(), "err") || !strings.Contains(errOut.String(), "queued") || !strings.Contains(errOut.String(), "waiting") {
		t.Fatalf("stdout=%q stderr=%q", out.String(), errOut.String())
	}
	if !strings.Contains(errOut.String(), "remote_exit_code=3 job_id=cmd") || strings.Contains(errOut.String(), "ssh_use_error_code=") {
		t.Fatalf("remote failure origin missing: %s", errOut.String())
	}
}

func TestRunExecSSHUseErrors(t *testing.T) {
	remoteZero := 0
	tests := []struct {
		name string
		msg  protocol.Message
		want int
	}{
		{"final", protocol.Message{Type: "final", OK: false, Error: "blocked", SSHUseErrorCode: "policy_blocked"}, 126},
		{"error", protocol.Message{Type: "error", Error: "timeout", SSHUseErrorCode: "approval_timeout"}, 124},
		{"deduplicated", protocol.Message{Type: "command", ID: "existing", Record: &model.CommandRecord{SSHUseErrorCode: "command_timeout", RemoteExitCode: &remoteZero}}, 124},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			restore := stubCLI(t, &out, &errOut)
			defer restore()
			connectFn = func() (protocol.Connection, error) {
				clientConn, serverConn := testutil.Pipe()
				go func() {
					defer serverConn.Close()
					dec := protocol.NewDecoder(serverConn)
					enc := protocol.NewEncoder(serverConn)
					var req protocol.Message
					_ = dec.Decode(&req)
					_ = enc.Encode(tt.msg)
				}()
				return clientConn, nil
			}
			if code := RunExec([]string{"prod", "--", "uptime"}); code != tt.want {
				t.Fatalf("code=%d want=%d stderr=%q", code, tt.want, errOut.String())
			}
			serviceCode := tt.msg.SSHUseErrorCode
			if tt.msg.Record != nil {
				serviceCode = tt.msg.Record.SSHUseErrorCode
			}
			if !strings.Contains(errOut.String(), "ssh_use_error_code="+serviceCode) || strings.Contains(errOut.String(), "remote_exit_code=") {
				t.Fatalf("service failure origin missing: %s", errOut.String())
			}
		})
	}
}

func TestRunExecSetupErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	defer stubCLI(t, &out, &errOut)()
	connectFn = func() (protocol.Connection, error) { return nil, errors.New("connect bad") }
	if code := RunExec([]string{"prod", "--", "uptime"}); code != 1 {
		t.Fatal(code)
	}
}

func TestRunExecDecodeErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	restore := stubCLI(t, &out, &errOut)
	defer restore()
	connectFn = func() (protocol.Connection, error) {
		clientConn, serverConn := testutil.Pipe()
		go func() {
			defer serverConn.Close()
			dec := protocol.NewDecoder(serverConn)
			var req protocol.Message
			_ = dec.Decode(&req)
			// The session closes after acceptance; the CLI must report an uncertain outcome.
		}()
		return clientConn, nil
	}
	if code := RunExec([]string{"prod", "--", "uptime"}); code != 1 {
		t.Fatalf("code=%d stderr=%q", code, errOut.String())
	}
}

var connectFn func() (protocol.Connection, error)
var managementRequestFn func(context.Context, protocol.Message) (protocol.Message, error)

type cliTestServer struct{}

func (cliTestServer) Name() string                                         { return "test" }
func (cliTestServer) Endpoint() string                                     { return "test:7443" }
func (cliTestServer) Connect(context.Context) (protocol.Connection, error) { return connectFn() }
func (cliTestServer) Request(ctx context.Context, m protocol.Message) (protocol.Message, error) {
	return managementRequestFn(ctx, m)
}
func stubCLI(t *testing.T, out, errOut *bytes.Buffer) func() {
	t.Helper()
	oldLoad, oldConnect, oldRequest := loadManagerFn, connectFn, managementRequestFn
	oldOut, oldErr, oldWD, oldPID := stdout, stderr, getwdFn, getpidFn
	stdout, stderr = out, errOut
	connectFn = func() (protocol.Connection, error) { return nil, errors.New("connect not stubbed") }
	managementRequestFn = func(context.Context, protocol.Message) (protocol.Message, error) {
		return protocol.Message{OK: true}, nil
	}
	loadManagerFn = func(string) (*client.Manager, error) {
		return &client.Manager{Servers: []client.Server{cliTestServer{}}}, nil
	}
	getwdFn = func() (string, error) { return "/work", nil }
	getpidFn = func() int { return 42 }
	return func() {
		loadManagerFn, connectFn, managementRequestFn = oldLoad, oldConnect, oldRequest
		stdout, stderr, getwdFn, getpidFn = oldOut, oldErr, oldWD, oldPID
	}
}
