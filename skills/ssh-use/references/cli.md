# CLI results and recovery

## Discovery and prerequisites

`ssh-use hosts list --json` returns an array of `{server, result, error?}` entries. `result` contains `type: "hosts"`, `ok`, a per-server `config_revision`, and `hosts` keyed by registered alias. A partial failure preserves successful entries and exits nonzero; do not assume a host is unique from an incomplete inventory. `hosts get --server <name> <alias> --json` returns one `{server, result}` envelope with `result.host_config`.

Host fields are configured `addr`, `user`, `port`, `key`, and `tags`; empty user/key or port=0 inherits defaults on that server. Queries may start the managed local server but never establish target SSH sessions. The raw response includes private-key paths; never expose or save them.

Both local and remote servers require registered hosts and authenticated identities. CLI execution uses the registered agent bundle; TUI approval uses the separately registered admin bundle. Missing roles never fall back to another role. `SSH_USE_SERVERS_CONFIG` selects a registry; old single-endpoint environment variables and implicit client.yaml selection are removed. Do not change the operator's registry or credentials.

`jobs list` aggregates the current identity's recent tasks per server. `jobs get --server <name> <job-id>` reads a saved record; it does not attach to live output. No doctor, recursive copy, interactive PTY, CLI approval or jobs cancel command is available.

## Results

`exec` writes remote stdout to stdout and remote stderr to stderr, alongside CLI status messages. A completed remote process preserves its exit code. On a nonzero remote exit the CLI adds `ssh-use: remote_exit_code=N job_id=...`. A service-reported failure adds `ssh-use: ssh_use_error_code=CODE job_id=...`. Treat these as diagnostics, not a structured JSON event stream; remote stderr can contain similar text. Confirm from `jobs get` when the origin is uncertain.

| Service error | CLI exit | Agent action |
| --- | --- | --- |
| `approval_rejected`, `policy_blocked` | 126 | Stop the operation and report the refusal. |
| `approval_timeout` | 124 | Approval expired; report it. Resubmission requires a new authorized attempt. |
| `command_timeout` | 124 | Remote effects may already exist; inspect before retrying. |
| `cancelled` | 130 | Check recorded state before claiming all remote work stopped. |
| `policy_error` | 125 | Operator must fix policy/configuration. |
| `connection_failed`, `ssh_failed` | 255 | Report the connection/execution error; do not switch transports. |
| Other service/transport errors | 1 | Read the diagnostic and any available job state. |
| Invalid CLI arguments | 2 | Correct syntax only; do not infer this is a remote exit. |

A remote program can also exit with 1, 2, 124, 125, 126, 130, or 255. Never classify solely by the number. Early CLI argument/config/transport failures may have no service error marker or job ID.

`ssh-use jobs get --server <name> <job-id>` returns `{server, result}` JSON with the record in `result.record`. Relevant fields are `id`, `host`, `status`, `remote_exit_code`, `ssh_use_error_code`, `error`, `stdout`, `stderr`, `stdout_truncated`, and `stderr_truncated`. Saved output is redacted and bounded; use truncation flags and do not treat it as a full recovered transcript.

| Recorded status | Meaning |
| --- | --- |
| `CREATED`, `PAUSED`, `PENDING_APPROVAL`, `APPROVED`, `QUEUED`, `RUNNING` | Nonterminal; do not submit a duplicate. |
| `DONE` | Completed successfully. |
| `FAILED` | Inspect `remote_exit_code` versus `ssh_use_error_code`. |
| `REJECTED`, `BLOCKED` | Refused; do not evade or automatically resubmit. |
| `TIMEOUT`, `CANCELLED` | Recorded timeout/cancellation; remote effects may exist. |
| `UNKNOWN`, `CANCEL_FAILED` | Completion or cancellation is uncertain; verify before another mutation. |

## Recovery on any server

Keep the original alias, command string, request ID, and gateway identity. A request ID is 1–128 characters; choose a unique value for each logical operation and do not reuse a tutorial's literal example ID.

1. A temporary output-stream disconnection reconnects automatically with a cursor. Continue waiting on the original CLI process while it does so.
2. If the CLI exits, retain the reported job ID and request ID. Query `jobs get --server <name> <job-id>` when known. An accepted command continues during an ordinary network disconnect.
3. If acceptance is uncertain, repeat only the identical `exec --server <name> --request-id <original-id> <original-alias> -- '<original-command>'` against the same gateway identity. The gateway returns the existing job rather than running it again. A different command under that ID is rejected. This is a recovery lookup, not authorization for a new mutation.
4. A duplicate request does not reattach the original live output; it can return the existing job with a nonzero CLI status while the job is pending or its saved result is unknown. Inspect `jobs get`, and do not assign a fresh ID just to make the CLI return success.
5. After service restart, unfinished tasks can become `UNKNOWN`; they are not resumed/re-executed. Verify the remote outcome and obtain a clear decision before a new attempt.

Deduplication is identical on local and remote servers and does not promise exactly-once remote effects. Server identity is part of the task identity; never retry the same logical operation on a different server or under a different credential. File transfers have no request-ID recovery or automatic resume. After a failed transfer, check source/destination state before a deliberate new transfer; `--atomic` reduces partial destination replacement but does not make network failures a resumable transfer.
