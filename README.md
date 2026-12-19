# easytier-monitor

EasyTier 节点监测服务，采集节点状态、隧道质量与负载，写入本地 SQLite 并提供只读 HTTP JSON API。

## 工作原理

服务托管单个 `easytier-core` 子进程，为每个节点派生独立的只读探测实例（不创建 TUN、不监听端口、不中继数据），周期性经本地 RPC 与可选 TCP 握手采集数据并存入 SQLite。

按节点是否填写 `network_name` 自动区分两种模式：

- `basic`：未填写 `network_name`。以临时网络接入公共节点，仅需连接地址。
- `full`：已填写 `network_name`。加入目标所在组网，同时采集节点版本与外网负载。

| 指标 | `basic` | `full` |
| :--- | :---: | :---: |
| 在线状态、24h / 30d 可用率 | ✓ | ✓ |
| 隧道协议、延迟、丢包率 | ✓ | ✓ |
| TCP 握手探测（可选） | ✓ | ✓ |
| 节点版本 | — | ✓ |
| 外网负载（活跃/缓存网络、节点数、来源分类） | — | ✓ |

## 配置

从 Release 下载对应平台发行包并解压后，编辑根目录下的 `config.toml` 中的 `[nodes.<id>]`。

最小配置（`basic` 模式）：

```toml
[nodes.public_node]
name = "公共节点"
uri = "tcp://node.example.org:11010"
```

加入目标组网（`full` 模式）：

```toml
[nodes.owned_node]
name = "自有节点"
uri = "tcp://node.example.org:11010"
network_name = "your-network"
network_secret = "your-secret"
peer_public_key = "" # 可选；填写后自动启用安全模式并校验公钥
```

完整配置项与约束见 [配置参考](docs/configuration.md)。

## 使用

```text
easytier-monitor [--config config.toml] [--check] [--version]
```

- `--config`：配置文件路径，默认读取 `ETM_CONFIG` 或当前目录下的 `config.toml`。
- `--check`：校验配置及派生的 EasyTier 实例配置后退出。
- `--version`：显示版本号。

## HTTP API

默认监听 `127.0.0.1:8080`，提供只读 `GET` 接口（支持 `gzip` 与可配置的 CORS）：

- `GET /healthz`：存活检查
- `GET /api/nodes`：全部节点当前状态与可用率
- `GET /api/nodes/{id}`：单个节点当前状态
- `GET /api/nodes/{id}/history?range=1h|24h|7d|30d`：历史时序与状态事件（默认 `24h`）

字段定义与响应示例见 [HTTP API 参考](docs/api.md)。

## 许可证

- 本项目基于 [AGPL-3.0](LICENSE) 发布。
- 发行包随附未修改的 [EasyTier](https://github.com/EasyTier/EasyTier)（LGPL-3.0），相关许可证与源码说明随包附带。
