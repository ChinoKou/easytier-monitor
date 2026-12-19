# HTTP API 参考

所有响应使用 `application/json; charset=utf-8`。当请求头包含 `Accept-Encoding: gzip` 时自动返回 `gzip` 压缩响应。

## 缓存与跨域策略

* `/healthz`、`/api/nodes`、`/api/nodes/{id}`：`Cache-Control: no-store`
* `/api/nodes/{id}/history`：`Cache-Control: public, max-age=10`
* 配置 `server.allow_origin` 后返回 `Access-Control-Allow-Origin`；非 `*` 时附加 `Vary: Origin`，并对 `OPTIONS` 预检返回 `204 No Content`。

## 节点状态枚举 (`state`)

| 值 | 含义 |
| :--- | :--- |
| `starting` | 服务刚启动，尚未完成首轮采集（已从数据库预热 24h/30d 可用率） |
| `connecting` | 首次未检测到直连，等待下轮确认 |
| `online` | 已建立直连 |
| `offline` | 连续两次采集未检测到直连 |
| `unknown` | 本地 EasyTier RPC 异常或超时 |
| `stale` | 最近采样时间超过 `2 * interval + timeout`，由读取时合成 |

## 接口明细

### `GET /healthz`

```json
{"status": "ok"}
```

### `GET /api/nodes`

返回按节点 ID 字典序排列的状态数组：

```json
{
  "nodes": [
    {
      "id": "node1",
      "name": "示例节点",
      "mode": "full",
      "checked_at": "2026-12-19T13:27:38.1032119Z",
      "state": "online",
      "online": true,
      "version": "2.7.1-0d9c52b1-20261115",
      "tunnel_protocol": "tcp",
      "latency_ms": 38.42,
      "loss_rate": 0,
      "tcp_latency_ms": 32.15,
      "tcp_online": true,
      "load": {
        "cached_networks": 120,
        "active_networks": 45,
        "active_peers": 98,
        "single_peer_networks": 20,
        "multi_peer_networks": 25,
        "network_sources": {
          "其他": 45
        }
      },
      "last_24h": { "uptime_pct": 100, "known_samples": 5760 },
      "last_30d": { "uptime_pct": 99.94, "known_samples": 172800 }
    }
  ]
}
```

说明：
* `mode` 为 `"basic"` 时，`version` 省略、`load` 恒为 `null`。
* `mode` 为 `"full"` 时，重连后前 10 秒内 `load` 为 `null`（跳过 OSPF 初始同步期）；若期间 summary 与外网列表计数不一致则丢弃该帧负载（返回 `null`）；空闲在线节点返回各项为 `0` 的对象。
* `tcp_latency_ms` 与 `tcp_online` 仅在节点配置了 `tcp_ping` 时有值，否则为 `null`。

### `GET /api/nodes/{id}`

返回单个节点对象，结构与 `/api/nodes` 中的元素一致。节点不存在时返回 `404`。

### `GET /api/nodes/{id}/history`

查询参数：

| `range` | 窗口 | `step_seconds` | `points` 元素结构 |
| :--- | :--- | ---: | :--- |
| `1h` | 最近 1 小时 | `0` | 原始采样对象（字段与单次 `Sample` 一致） |
| `24h`（默认） | 最近 24 小时 | `60` | 1 分钟聚合桶 |
| `7d` | 最近 7 天 | `3600` | 1 小时聚合桶 |
| `30d` | 最近 30 天 | `3600` | 1 小时聚合桶 |

参数非法返回 `400`，节点不存在返回 `404`。

聚合桶响应示例（`step_seconds > 0`）：

```json
{
  "id": "node1",
  "range": "24h",
  "step_seconds": 60,
  "from": "2026-12-18T13:17:00Z",
  "points": [
    {
      "at": "2026-12-19T13:17:00Z",
      "online_samples": 4,
      "known_samples": 4,
      "samples": 4,
      "load_samples": 4,
      "tcp_online_samples": 4,
      "tcp_known_samples": 4,
      "latency_ms": { "n": 4, "sum": 152.0, "min": 35.1, "max": 41.2 },
      "tcp_latency_ms": { "n": 4, "sum": 128.0, "min": 30.2, "max": 34.0 },
      "loss_rate": { "n": 4, "sum": 0, "min": 0, "max": 0 },
      "active_networks": { "n": 4, "sum": 180, "min": 44, "max": 46 },
      "cached_networks": { "n": 4, "sum": 480, "min": 120, "max": 120 },
      "active_peers": { "n": 4, "sum": 392, "min": 96, "max": 100 },
      "single_peer_networks": { "n": 4, "sum": 80, "min": 19, "max": 21 },
      "multi_peer_networks": { "n": 4, "sum": 100, "min": 24, "max": 26 },
      "source_sums": { "其他": 180 }
    }
  ],
  "events": [
    { "at": "2026-12-19T13:17:24Z", "state": "online" }
  ]
}
```

* `points` 按时间升序排列；每个统计项保留独立有效计数 `n`，避免缺失样本拉低均值。
* `events` 按时间降序最多返回 500 条；超出时响应中会包含 `"events_truncated": true`。
