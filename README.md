# ssh-use

面向 AI Agent 的 SSH 命令执行和文件传输工具，提供连接复用、策略检查、TUI 人工审批和审计。支持同时连接本地和多个远程 server，使用同一套协议、任务服务和审批流程。

```bash
go install github.com/zhiylee/ssh-use/cmd/ssh-use@latest
# 从当前源码构建
go build -o ssh-use ./cmd/ssh-use
```

## 给 AI Agent 安装 Skill

Skill 是 Agent 的使用入口：先发现并确认主机，再通过 CLI 执行命令或传输文件，等待人工审批，并正确处理失败、取消和断线。Skill 随二进制内置，安装无需克隆仓库或访问网络。

```bash
# 安装到当前用户；选择正在使用的 Agent
ssh-use skill install --agent claude
ssh-use skill install --agent opencode
ssh-use skill install --agent codex

# 也可安装到当前项目，供团队提交和共享
ssh-use skill install --agent claude --scope project
```

在 Claude Code 中用 `/ssh-use` 调用；OpenCode 可要求「使用 ssh-use skill」；Codex 可用 `$ssh-use`。也可直接提出远程操作请求，由 Agent 根据 Skill 描述选择。示例：「使用 ssh-use 检查 prod 的磁盘空间」「将 ./app.tar.gz 上传到 prod 的 /srv/app.tar.gz」。安装目录、升级、凭据配置和验收方法见 [Agent Skill 接入说明](docs/agent-skill.md)。

Skill 本身不授予权限。远程客户端应使用 `agent` 身份；用户通过另一个使用 `admin` 身份的 TUI 审批。缺少 CLI、主机配置或凭据时，Agent 会报告缺失项。

## Docker Compose 部署

推荐用 Docker Compose 在单台 Linux 服务器上运行集中服务端。仓库提供多阶段 Dockerfile、非 root 服务、持久化目录及初始化脚本；需要已运行的 Docker Engine 和 Docker Compose 插件（v2 或后续版本）。

```bash
# 在仓库根目录执行；域名/IP 必须是客户端实际访问的地址
./deploy/init.sh ssh-gateway.example.com

# 安装服务端专用 SSH 私钥和已经核实的目标机公钥清单
install -m 600 /path/id_ed25519_ssh_use deploy/state/ssh/id_ed25519_ssh_use
install -m 600 /path/verified_known_hosts deploy/state/ssh/known_hosts

# 编辑脚本生成的 .env，将 SSH_USE_BIND_ADDR 设为服务端 LAN/VPN IP 或 0.0.0.0
docker compose up -d
docker compose logs --tail=100 ssh-use
```

默认只发布宿主机 `127.0.0.1:7443`。初始化脚本保留已有 `.env` 和配置，拒绝覆盖已有凭据；生成的客户端目录位于 `deploy/state/server/admin/` 和 `agent/`，可按下文连接客户端。新增主机时，SSH 私钥路径使用**容器内路径** `/home/ssh-use/.ssh/id_ed25519_ssh_use`。

非 root 用户初始化时，容器使用该用户的 UID/GID；root 初始化时使用 `10001:10001`，后续安装文件也需保持该所有权。升级、独立设备凭据、备份及目录权限详见 [Compose 部署说明](deploy/README.md)。

## 服务端模式

```text
                    ┌─ 本地 server（Unix socket + TLS）
CLI / TUI / Agent ──┼─ office server（TCP + TLS）        ── SSH / SFTP ── 目标服务器
                    └─ cloud server（TCP + TLS）
                     同一套 gRPC / Protobuf Gateway API
```

服务器清单、策略、SSH 私钥、known_hosts、连接池和审计数据库都在服务端。客户端只需要服务端地址、CA 证书和访问 token。文件以数据块流式中转，不在服务端落地完整文件；本地文件路径始终属于发起 `cp` 的客户端。

### 1. 初始化服务端

在服务端机器上执行，`--host` 必须是客户端实际访问的域名或 IP：

```bash
ssh-use server init --dir ./ssh-use-server --host ssh-gateway.example.com
ssh-use server --dir ./ssh-use-server --listen 0.0.0.0:7443
```

初始化生成：

```text
ssh-use-server/
  tls.crt, tls.key       服务端 TLS 证书和私钥
  auth.yaml             客户端身份、角色与 token 的 SHA-256
  admin/                管理员客户端配置目录
  agent/                执行客户端配置目录
```

目录权限为 0700，文件权限为 0600；已存在的目录不会被覆盖。初始化证书有效期一年，到期前需更换证书并更新客户端信任文件。也可使用自己管理的证书：

```bash
ssh-use server --listen 0.0.0.0:7443 \
  --tls-cert /path/server.crt --tls-key /path/server.key \
  --auth-file /path/auth.yaml
```

默认只监听 `127.0.0.1:7443`；远程访问需显式指定监听地址，并确保客户端可达。远程协议为 gRPC + 二进制 Protobuf + TLS 1.3（HTTP/2），默认端口仍为 7443。反向代理需支持 gRPC、HTTP/2 和长时间流式请求，也可以使用 TCP 透传；普通 HTTP/1 代理不能直接接入。客户端配置、证书和 token 文件格式保持不变。

服务端默认配置仍为 `~/.config/ssh-use/config.yaml`，审计库为 `~/.local/share/ssh-use/ssh-use.db`。可用 `SSH_USE_CONFIG_PATH` 和 `SSH_USE_DATA_DIR` 指定独立目录。同一数据目录只能启动一个 daemon 或 server。建议用专用系统账户运行，进程由 systemd 等服务管理器托管；SIGINT/SIGTERM 会关闭监听并取消当前任务。

### 2. 注册和同时连接多个 server

将服务端生成的客户端凭据目录通过可信方式复制到设备，再显式注册：

```bash
ssh-use servers add office \
  --agent /path/office/agent/client.yaml \
  --admin /path/office/admin/client.yaml
ssh-use servers add cloud \
  --agent /path/cloud/agent/client.yaml \
  --admin /path/cloud/admin/client.yaml
ssh-use servers list
ssh-use tui
```

没有注册清单时，默认提供一个自动管理的 `local` server。首次使用生成独立的 admin/agent 凭据并自动启动；注册远程 server 会保留该条目。需要移除某个连接时使用 `ssh-use servers remove <name>`；不会停止服务端或删除其数据。至少保留一个连接，最多配置一个自动管理的本地实例。

清单默认位于 `~/.config/ssh-use/servers.yaml`，遵循 `XDG_CONFIG_HOME` 和 `SSH_USE_CONFIG_PATH` 的同级目录；可用 `SSH_USE_SERVERS_CONFIG` 指定独立清单。格式如下：

```yaml
servers:
  local:
    local: true
  office:
    agent: ./office/agent/client.yaml
    admin: ./office/admin/client.yaml
  cloud:
    agent: ./cloud/agent/client.yaml
    admin: ./cloud/admin/client.yaml

tui:
  theme: dark                 # dark / light / mono
  focus_pending: true
  bell_on_pending: false
```

YAML 中的凭据路径相对于清单目录；`servers add` 将输入路径保存为绝对路径。每端可以只配置一种角色，缺失的角色会明确报错，不会借用另一角色或切换到其他 server。执行、传输、主机查询和任务查询使用 agent 凭据；主机写操作和 TUI 使用 admin 凭据。主题、聚焦和提示音只属于客户端，放在此清单中；执行端的 `config.yaml` 只保存主机、策略、审批和审计配置。

每份便携凭据包内的 `client.yaml` 格式为：

```yaml
endpoint: ssh-gateway.example.com:7443
ca_file: ca.pem
token_file: token
```

证书和 token 的相对路径以该文件所在目录为基准。系统信任的 TLS 证书可省略 `ca_file`；没有禁用证书校验的开关。本地凭据由程序管理，连接地址为 `unix:///absolute/path/ssh-use.sock`，同样使用 TLS 和角色认证。

```bash
ssh-use hosts list --json               # 聚合各端，单端失败仍返回其他端结果
ssh-use exec --server office prod -- uptime
ssh-use cp --server cloud --atomic ./app.tar.gz prod:/srv/app.tar.gz
ssh-use jobs list
ssh-use jobs get --server office <任务ID>
```

省略 `--server` 时，单一连接直接使用；多个连接会查询清单，只有目标唯一且所有发现请求成功时才路由。主机或任务同名、任何一端离线导致无法确认唯一性，都会要求指定 server。新增主机在多连接下必须指定 `--server`。断线重试和任务查询应固定原 server 和身份，绝不会自动回退到本地。

`hosts list --json` 和 `jobs list` 返回数组，每项包含 `server`、`result` 和可选 `error`；单端查询也使用相同结构。`hosts get --json`、主机写操作的 JSON 和 `jobs get` 返回单个 `{server, result}` 对象，任务记录在 `result.record`。发生部分失败时保留成功数据，并以非零状态退出；每端配置版本独立。

TUI 始终并行订阅全部已配置 server。Review、Activity 和 Connections 显示来源，`[` / `]` 只切换筛选，不断开其他连接；`--server <name>` 指定初始筛选。每端独立重连、恢复事件游标和刷新快照，离线端保留上次数据并标记视图不完整。

审批、取消和连接关闭始终发回记录所属 server。Policy 页用 `j` / `k` 或上下方向键选择 server，规则详情和 `p` 暂停、`m` 模式、`!` 紧急停止均作用于高亮的 server；其他页面在多个 server 的聚合视图下需先用 `[` / `]` 选定作用范围。`E` 单独确认全部紧急停止，显示各端成功或失败结果。紧急停止只暂停新任务并取消待审批、排队任务，运行中任务需单独取消。

| 角色 | 权限 |
| --- | --- |
| admin | 管理主机、执行、传输、全部任务、TUI 审批、策略和连接控制 |
| agent | 查询主机、执行、传输、列出/查询/取消自己身份提交的任务 |

权限由各 server 验证。本地与远程的身份、策略和审计互相独立；同一系统账号能读取管理员 token 的进程仍能使用它。

### 3. 为每台设备签发独立凭据

在服务端本机执行；`--out` 必须是一个尚不存在的目录：

```bash
ssh-use server client add mac-admin --dir ./ssh-use-server \
  --role admin --endpoint ssh-gateway.example.com:7443 --out ./mac-admin
ssh-use server client add linux-agent --dir ./ssh-use-server \
  --role agent --endpoint ssh-gateway.example.com:7443 --out ./linux-agent
```

将各自配置目录复制到对应设备。每台设备使用不同 token 时，审计 `source` 会分别记录 `device:mac-admin`、`device:linux-agent`；客户端不能伪造它。初始化的 admin/agent 是引导用身份，多台设备共用同一 token 会被视为同一个身份。

撤销设备的新 RPC 权限：

```bash
ssh-use server client remove linux-agent --dir ./ssh-use-server
```

auth.yaml 在每次 RPC 开始时重新读取，修改无需重启；即使客户端复用已有连接，撤销后的新请求也会被拒绝。已开始的订阅、传输和任务不会因撤销自动终止；需要立即关闭所有已有会话时重启服务。最后一个管理员不能通过此命令删除。

## 服务器增删改查

这些命令操作指定 server 的主机配置；同名主机可以存在于不同 server。下面以 `office` 为例。

```bash
# 新增；--key 是执行端上的路径，远程模式下不是客户端路径
ssh-use hosts add --server office prod --addr 10.0.0.10 --user deploy --port 22 \
  --key /home/ssh-use/.ssh/id_ed25519_ssh_use --tags prod,app

ssh-use hosts list --server office
ssh-use hosts list --server office --json
ssh-use hosts get --server office prod --json

# 只修改给出的字段
ssh-use hosts update --server office prod --addr 10.0.0.11 --user deploy
ssh-use hosts update --server office prod --tags ''

ssh-use hosts delete --server office prod
```

`host` 是 `hosts` 的别名；`ls`、`rm` / `remove` 分别对应 `list`、`delete`。名称使用字母、数字、点、下划线和连字符，最长 128 字符。

`list/get` 展示保存的原始字段：空 user/key、port=0 表示继承执行端的 defaults。`update --user ''`、`--key ''`、`--port 0` 恢复对应默认值；`--tags ''` 清空标签。

写操作先获取配置版本，再提交修改；发生并发修改会返回 `config_conflict`，不会自动覆盖。自动化调用可传 `--if-revision <list/get返回的config_revision>`。配置验证成功后原子保存并热加载；失效的空闲连接会关闭，正在执行的操作继续使用自己的配置快照。等待审批或排队的任务如果发现配置变化，会拒绝执行并要求重新提交。

所有 server 都只能执行已登记的主机，未知主机不会被当作地址直接连接。服务端 SSH 认证继续使用现有专用私钥文件；第一版不支持加密 SSH 私钥或 ssh-agent。目标机的公钥必须预先核实并写入**服务端账户**的 `~/.ssh/known_hosts`，不会自动信任未知主机。

## 执行、审批和文件传输

```bash
ssh-use exec --server office prod -- uptime
ssh-use exec --server office prod -- 'systemctl restart nginx'
ssh-use tui              # 管理员打开；可在另一台设备审批
ssh-use cp --server office --atomic ./app.tar.gz prod:/srv/app.tar.gz
ssh-use cp --server office prod:/var/log/app.log ./app.log
```

exec 保持 stdout/stderr 和远端退出码语义。普通网络断开不取消已经接受的命令；服务端继续执行，受命令超时限制。Ctrl+C 会尝试发送显式取消请求，取消仍遵循现有 SSH 执行器的语义。

SSH 建连遇到 EOF、连接重置、连接被拒绝或网络超时等临时错误时，服务端自动重试，最多尝试 3 次，两次等待分别为 250ms、500ms。重试只发生在 SSH 连接建立阶段，适用于 exec 和 cp；认证失败、主机指纹校验失败及其他配置错误直接返回。每次连接仍受 `connect_timeout` 限制，整个操作受命令超时限制；取消或命令超时会立即打断握手和重试等待。远端命令或文件传输开始后不会自动重跑。

```bash
ssh-use jobs list          # 各 server 上当前执行身份的任务；JSON 输出
ssh-use jobs get --server office <任务ID>  # JSON 输出
```

命令提交与输出订阅是两个独立 RPC。输出订阅在临时断线后自动重连，并从最后收到的游标继续读取；不会再次提交或执行命令。每个任务最多保留约 4 MiB / 1024 条实时消息，已完成任务的输出日志合计上限约 32 MiB、最多 200 个任务；这些实时日志只在当前服务进程内保留。游标过期或服务重启后，CLI 会明确报错并输出任务 ID 和请求 ID，可用 `jobs get` 查询已保存的结果与有上限的输出。

每次 exec 自动生成请求 ID。需要重试同一次提交时，必须复用原 ID：

```bash
ssh-use exec --server office --request-id deploy-20261003-001 prod -- 'systemctl restart app'
```

同一设备身份、同一请求 ID、同一命令只接受一次，重复提交返回已有任务，不重跑；同一请求 ID 配不同命令会被拒绝。命令摘要和已接受标记持久化到 SQLite，即使审计记录按保留期清除，也不会重新执行旧 ID。请求标记目前不自动清理。CLI 不会自动重试 SSH 命令，也不保证远端操作恰好成功一次。

服务端异常退出后，未完成的历史任务标记为 `UNKNOWN`，可能已经产生远端影响，需要核对后决定是否重新提交。不会在重启时重新执行或恢复待审批任务。文件传输依赖客户端数据连接，断开后失败，不支持自动续传；下载失败会清理客户端临时文件，上传建议使用 `--atomic`。

## 远程通信与升级

管理、审批和查询使用普通 RPC；命令采用 `SubmitJob` + `WatchJob`；TUI 采用 `WatchEvents`；文件使用双向 `Transfer` 流，保留审批、Ready、校验和与本地写入确认流程。文件和 stdout/stderr 数据块使用 Protobuf `bytes`，不经过 Base64，单块上限 128 KiB。文件经服务端流式中转，服务端不落地完整文件。

同一客户端进程复用 gRPC 连接，普通 RPC 默认超时 10 秒；TUI 操作沿用 5 秒超时。不同 CLI 进程各自建立连接。服务端最多接收 128 个并发 RPC 和 128 个已接受的命令任务，单条客户端请求上限 1 MiB、服务端回复上限 8 MiB。慢输出订阅写入超过 10 秒会被断开，独立任务继续执行；文件传输仍受命令超时限制。

TUI 平时接收增量事件和每 10 秒一次的轻量心跳，临时断线后自动重连。事件窗口最多约 4 MiB / 1024 条消息，游标过期或服务重启后自动重新获取快照。TUI 中每个任务的 stdout/stderr 预览最多各 4 KiB；完整实时输出由命令的 `WatchJob` 流提供，持久化输出仍遵循审计配置。

升级到统一协议 v3 时，本地 daemon、远程服务端与客户端需要使用配套版本。先处理运行中和待审批的任务，再停止旧服务。首次启动 v3 之前，从服务端 `config.yaml` 移出顶层 `tui` 配置块。便携凭据包、现有 ssh-use 审计库和主机配置可沿用，不再自动转换旧 agent-ssh 审计字段。

在客户端的 shell 启动文件和 Agent 环境中移除旧连接变量，并清除当前 shell 中的值，否则连接命令会报错。

```bash
unset SSH_USE_CLIENT_CONFIG SSH_USE_SERVER SSH_USE_CA_FILE SSH_USE_TOKEN_FILE
```

按[注册和同时连接多个 server](#2-注册和同时连接多个-server)注册原凭据包，把移出的 `tui` 配置块保存到客户端 `servers.yaml`，再用 `ssh-use hosts list --server office` 验证，`office` 换成注册时使用的名称。

## 本地模式

本地 server 自动管理的凭据位于数据目录的 `local-server/`，监听运行目录的 `ssh-use.sock`。连接同样经过 gRPC / Protobuf / TLS、角色认证、请求去重、任务与输出订阅和审计；不会开放本地 TCP 端口。所有 server 都要求启用审计，并拒绝执行未登记主机。

隐式 `client.yaml` / `admin/client.yaml` 自动选择，以及 `SSH_USE_CLIENT_CONFIG`、`SSH_USE_SERVER`、`SSH_USE_CA_FILE`、`SSH_USE_TOKEN_FILE` 已移除。显式通过 `servers add` 注册凭据，使用 `--server` 选择目标，不维护旧配置适配层。

## 验证

```bash
go test ./...
go test -race ./...
go vet ./...
```

测试覆盖 TLS 信任与每次 RPC 的 token 校验、连接复用与权限撤销、角色权限、跨设备审批、配置冲突与持久化、并发提交去重、断线执行与输出恢复、TUI 事件重连与游标失效，以及二进制文件分块传输与下载确认。SSH/SFTP 执行器另有进程内真实 SSH 服务集成测试。

Protobuf 定义和生成代码位于 `internal/rpcpb/`。普通构建不需要安装 protoc；修改 `.proto` 后，在安装 protoc 的开发环境运行：

```bash
go generate ./internal/rpcpb
go test ./internal/protocol -run '^$' -bench BenchmarkChunkRoundTrip -benchmem
```

生成脚本使用固定版本的 Go 插件，并将临时工具安装在临时目录。基准测试测量 128 KiB 二进制 Protobuf 数据块的编解码，不能直接代表 SSH/SFTP 端到端吞吐。
