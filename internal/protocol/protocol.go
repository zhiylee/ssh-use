package protocol

import (
	"io"
	"time"

	"github.com/zhiylee/ssh-use/internal/config"
	"github.com/zhiylee/ssh-use/internal/model"
)

const ChunkSize = 128 * 1024
const MaxRequestSize = 1024 * 1024
const MaxMessageSize = 8 * 1024 * 1024

// DeadlineCloser controls a stream without owning its task.
type DeadlineCloser interface {
	io.Closer
	SetDeadline(time.Time) error
}

// Connection is a gRPC message session, over either a Unix socket or TCP/TLS.
type Connection interface {
	DeadlineCloser
	Send(Message) error
	Receive() (Message, error)
}

type Encoder struct{ encode func(Message) error }

func (e *Encoder) Encode(v Message) error { return e.encode(v) }

type Decoder struct{ decode func(*Message) error }

func (d *Decoder) Decode(v *Message) error { return d.decode(v) }

type Message struct {
	Cursor          uint64                   `json:"cursor,omitempty"`
	ConfigRevision  string                   `json:"config_revision,omitempty"`
	HostConfig      *config.Host             `json:"host_config,omitempty"`
	HostPatch       *HostPatch               `json:"host_patch,omitempty"`
	Hosts           map[string]config.Host   `json:"hosts,omitempty"`
	Type            string                   `json:"type"`
	RequestID       string                   `json:"request_id,omitempty"`
	OK              bool                     `json:"ok,omitempty"`
	ID              string                   `json:"id,omitempty"`
	Host            string                   `json:"host,omitempty"`
	Command         string                   `json:"command,omitempty"`
	Source          string                   `json:"source,omitempty"`
	CWD             string                   `json:"cwd,omitempty"`
	ClientPID       int                      `json:"client_pid,omitempty"`
	Payload         []byte                   `json:"-"`
	Seq             int64                    `json:"seq,omitempty"`
	Status          string                   `json:"status,omitempty"`
	RemoteExitCode  *int                     `json:"remote_exit_code,omitempty"`
	SSHUseErrorCode string                   `json:"ssh_use_error_code,omitempty"`
	Error           string                   `json:"error,omitempty"`
	Decision        string                   `json:"decision,omitempty"`
	Paused          bool                     `json:"paused,omitempty"`
	Mode            string                   `json:"mode,omitempty"`
	Direction       string                   `json:"direction,omitempty"`
	LocalPath       string                   `json:"local_path,omitempty"`
	RemotePath      string                   `json:"remote_path,omitempty"`
	Size            int64                    `json:"size,omitempty"`
	Bytes           int64                    `json:"bytes,omitempty"`
	FileMode        uint32                   `json:"file_mode,omitempty"`
	PreserveMode    bool                     `json:"preserve_mode,omitempty"`
	Atomic          bool                     `json:"atomic,omitempty"`
	Checksum        string                   `json:"checksum,omitempty"`
	TUIConnected    bool                     `json:"tui_connected,omitempty"`
	Elapsed         string                   `json:"elapsed,omitempty"`
	Position        int                      `json:"position,omitempty"`
	Record          *model.CommandRecord     `json:"record,omitempty"`
	Commands        []model.CommandRecord    `json:"commands,omitempty"`
	Connections     []model.ConnectionStatus `json:"connections,omitempty"`
	PolicyRules     []model.PolicyRuleView   `json:"policy_rules,omitempty"`
	Revision        uint64                   `json:"revision,omitempty"`
	PolicyDecision  *model.PolicyDecision    `json:"policy_decision,omitempty"`
	RuntimeSettings *RuntimeSettings         `json:"runtime_settings,omitempty"`
}

// Pointer fields preserve the difference between omitted and explicitly cleared values.
type HostPatch struct {
	Addr *string   `json:"addr,omitempty"`
	User *string   `json:"user,omitempty"`
	Port *int      `json:"port,omitempty"`
	Key  *string   `json:"key,omitempty"`
	Tags *[]string `json:"tags,omitempty"`
}

type RuntimeSettings struct {
	Generation          uint64   `json:"generation"`
	Mode                string   `json:"mode"`
	PolicyDefaultAction string   `json:"policy_default_action"`
	BuiltinRules        bool     `json:"builtin_rules"`
	AuditStoreOutput    string   `json:"audit_store_output"`
	AuditRetentionDays  int      `json:"audit_retention_days"`
	RedactSecrets       bool     `json:"redact_secrets"`
	ConfirmRisks        []string `json:"confirm_risks"`
}

func NewEncoder(sender interface{ Send(Message) error }) *Encoder {
	return NewMessageEncoder(sender.Send)
}
func NewDecoder(receiver interface{ Receive() (Message, error) }) *Decoder {
	return NewMessageDecoder(receiver.Receive)
}
func NewMessageEncoder(send func(Message) error) *Encoder { return &Encoder{encode: send} }
func NewMessageDecoder(receive func() (Message, error)) *Decoder {
	return &Decoder{decode: func(v *Message) error {
		msg, err := receive()
		if err == nil {
			*v = msg
		}
		return err
	}}
}

func Chunk(kind, id string, seq int64, data []byte) Message {
	return Message{
		Type:    kind,
		ID:      id,
		Seq:     seq,
		Payload: append([]byte{}, data...),
	}
}
