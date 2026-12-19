# 开发与发版指南

## 环境要求

* Go 版本与 [go.mod](../go.mod) 一致（纯 Go 依赖，构建和交叉编译无需 CGO）。
* 若国内网络拉取 Go 模块超时，可设置 `GOPROXY=https://goproxy.cn,direct`。

## 常用开发命令

在仓库根目录执行：

```bash
# 静态检查
go vet ./...

# 运行全部测试
go test -count=1 ./...

# Linux / macOS 启用竞态检测
go test -race -count=1 ./...
```

## 交叉编译与发行包构建

发行打包工具位于 `cmd/release`，会依次执行单测、`CGO_ENABLED=0` 交叉编译、提取并校验对应平台的 `easytier-core`、从配置 Schema 生成默认 `config.toml`、附带许可证，并产出可复现的 `.tar.gz` / `.zip` 与 `checksums.txt`。

```bash
# 构建全部目标平台（linux/amd64, linux/arm64, windows/amd64）
go run ./cmd/release --version v1.0.0

# 仅构建指定平台，跳过重复单测
go run ./cmd/release --version dev --targets linux/amd64,windows/amd64 --skip-tests
```

常用参数：

| 参数 | 默认值 | 说明 |
| :--- | :--- | :--- |
| `--version` | `dev` | 版本号，需匹配 `dev` 或 `vMAJOR.MINOR.PATCH[-suffix]` |
| `--targets` | `all` | 目标列表，`all` 或逗号分隔的 `os/arch` |
| `--out` | `dist` | 产物输出目录 |
| `--cache` | `.cache/release` | 上游 EasyTier 发行包本地缓存目录 |
| `--skip-tests` | `false` | 跳过打包前的 `go test ./...` |

### 缓存与代理说明

* `.cache/release` 缓存从 GitHub 下载的上游 `easytier-*-vX.Y.Z.zip`，每次命中都会重新校验 SHA256；目录已加入 `.gitignore`，不会进入仓库或发行包。
* 若直连 GitHub 较慢，可通过标准环境变量 `HTTPS_PROXY` / `HTTP_PROXY` 指定代理。

### 发行包内容布局

```text
easytier-monitor/
├── easytier-monitor[.exe]
├── config.toml                       # 打包时由 Schema 生成（Unix 模式 0600）
├── LICENSE                           # 本项目 AGPLv3
├── bin/
│   ├── easytier-core[.exe]
│   └── Packet.dll                    # 仅 Windows
└── licenses/EasyTier/
    ├── COPYING.LESSER
    ├── COPYING
    └── SOURCE.txt
```

## GitHub Actions 工作流

* [.github/workflows/ci.yml](../.github/workflows/ci.yml)：在 push / PR 上运行 `go vet`、`go test -race` 与三平台交叉编译验证。
* [.github/workflows/release.yml](../.github/workflows/release.yml)：手动 `workflow_dispatch` 触发。留空 `release_tag` 执行 dry-run 仅上传构建产物；填写已推送的 Git tag 时构建并创建 Draft Release。

## 升级内置 EasyTier Core 版本清单

升级 `easytier-core` 版本时，请同步检查以下位置：

1. [cmd/release/manifest.go](../cmd/release/manifest.go)：更新 `coreVersion` 与各平台压缩包的 `CoreHash`。
2. [internal/easytier/wire.proto](../internal/easytier/wire.proto) 与 [internal/easytier/rpc.go](../internal/easytier/rpc.go)：核对上游 `api_instance.proto` 中 `PeerManageRpc` 的方法顺序（1-based `MethodIndex`）及字段编号是否有变化。
3. [third_party/easytier/](../third_party/easytier/)：若上游 `LICENSE` 文本有变动，同步更新并更新 `manifest.go` 中的 `lgplHash` / `gplHash`。
4. 运行 `go test ./...` 并用目标版本的真实节点做一次 `--check` 与双模式实机验证。
