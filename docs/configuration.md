# 配置参考

`easytier-monitor` 使用 TOML 配置文件（默认读取环境变量 `ETM_CONFIG` 或当前目录下的 `config.toml`）。解析时启用严格模式，未知字段会报错并指出对应行号。

## 完整示例

```toml
[server]
listen = "127.0.0.1:8080"
allow_origin = ""

[monitor]
interval = "15s"
timeout = "5s"

[easytier]
core_path = ""
rpc = "127.0.0.1:15888"
runtime_dir = ""

[storage]
path = "./data/monitor.db"

[sources]
# "prefix-" = "自定义分类"

[nodes.public_node]
name = "公共节点"
uri = "tcp://node.example.org:11010"

[nodes.owned_node]
name = "自有节点"
uri = "tcp://node2.example.org:11010"
network_name = "your-network"
network_secret = "your-secret"
peer_public_key = ""
tcp_ping = "node2.example.org:11010"
```

## 字段说明

### `[server]`

| 字段 | 默认值 | 约束与说明 |
| :--- | :--- | :--- |
| `listen` | `"127.0.0.1:8080"` | HTTP API 监听地址（`host:port`），不得与 `easytier.rpc` 端口冲突（含 `0.0.0.0` / `::` 通配冲突） |
| `allow_origin` | `""` | 可选，允许跨域读取的来源，如 `"https://status.example.org"` 或 `"*"`；留空不输出 CORS 头 |

### `[monitor]`

| 字段 | 默认值 | 约束与说明 |
| :--- | :--- | :--- |
| `interval` | `"15s"` | 单节点采集周期，`1s` 至 `5m` 的整秒 |
| `timeout` | `"5s"` | 单轮采集超时，`>= 1ms` 且严格小于 `interval` |

### `[easytier]`

| 字段 | 默认值 | 约束与说明 |
| :--- | :--- | :--- |
| `core_path` | `""` | `easytier-core` 可执行文件路径；相对路径以配置文件所在目录为基准，留空默认使用程序所在目录下的 `bin/easytier-core`（Windows 为 `.exe`） |
| `rpc` | `"127.0.0.1:15888"` | 受管 `easytier-core` 本地 RPC 监听地址，仅允许回环 IP（如 `127.0.0.1`、`::1`） |
| `runtime_dir` | `""` | 派生实例 `.toml` 的输出目录；留空默认位于 `storage.path` 同级目录下的 `instances/`（路径中不可包含英文逗号 `,`） |

### `[storage]`

| 字段 | 默认值 | 约束与说明 |
| :--- | :--- | :--- |
| `path` | `"./data/monitor.db"` | SQLite（WAL）数据库文件路径；相对路径以配置文件所在目录为基准 |

### `[sources]`

外部网络名前缀到公开分类标签的映射，按**最长前缀匹配**。未命中任何前缀的网络归入 `"其他"`；留空则全部归入 `"其他"`。仅在 `full` 模式的 `load.network_sources` 中生效。

### `[nodes.<id>]`

每个被监控节点使用独立子表，`<id>` 需匹配 `^[a-z0-9][a-z0-9_-]{0,47}$`（且不可为 Windows 保留设备名）。`<id>` 作为 SQLite 历史数据主键，请勿随意修改或复用。

| 字段 | 必填 | 默认值 | 说明 |
| :--- | :--- | :--- | :--- |
| `name` | 是 | `""` | 公开显示名称 |
| `uri` | 是 | `""` | 目标节点连接或发现页地址（需包含 scheme 与主机名，如 `tcp://...`、`https://...`） |
| `network_name` | 否 | `""` | 填写后启用 `full` 模式（同网完整监测）；留空则启用 `basic` 模式（匿名基础监测） |
| `network_secret` | 否 | `""` | 同网组网密码；必须配合 `network_name` 使用，建议配置文件保持 `0600` 权限 |
| `peer_public_key` | 否 | `""` | 可选，目标节点的 32 字节 Base64 公钥；填写后自动启用 EasyTier 安全模式并校验公钥 |
| `tcp_ping` | 否 | `""` | 可选，独立 TCP 握手探测地址（`host:port`），与 EasyTier 隧道探测并发执行 |
