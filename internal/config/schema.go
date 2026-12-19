package config

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// Default values shared between runtime defaults and the declarative Schema.
const (
	DefaultListen      = "127.0.0.1:8080"
	DefaultAllowOrigin = ""
	DefaultInterval    = "15s"
	DefaultTimeout     = "5s"
	DefaultCorePath    = ""
	DefaultCoreRPC     = "127.0.0.1:15888"
	DefaultRuntimeDir  = ""
	DefaultStoragePath = "./data/monitor.db"
)

// Schema is the single source of truth describing config.toml sections, fields,
// defaults, and documentation. Both `init` and release packaging render the
// default config.toml directly from this schema.
type Schema struct {
	Title    string    `json:"title"`
	Summary  string    `json:"summary"`
	Sections []Section `json:"sections"`
}

// Section describes a top-level TOML table or table map.
type Section struct {
	Key            string      `json:"key"`
	Description    string      `json:"description"`
	ExampleComment string      `json:"example_comment,omitempty"`
	Fields         []Field     `json:"fields,omitempty"`
	EntryTable     *EntryTable `json:"entry_table,omitempty"`
}

// Field describes a scalar key inside a TOML table.
type Field struct {
	Key         string `json:"key"`
	Type        string `json:"type"`
	Default     any    `json:"default"`
	Required    bool   `json:"required,omitempty"`
	Sensitive   bool   `json:"sensitive,omitempty"`
	Description string `json:"description"`
	Constraint  string `json:"constraint,omitempty"`
}

// EntryTable describes a dynamic sub-table collection such as [nodes.<id>].
type EntryTable struct {
	ExampleKey  string  `json:"example_key"`
	KeyPattern  string  `json:"key_pattern"`
	Description string  `json:"description"`
	Fields      []Field `json:"fields"`
}

// DefaultSchema returns the canonical configuration schema for easytier-monitor.
func DefaultSchema() Schema {
	return Schema{
		Title:   "EasyTier Monitor 配置文件",
		Summary: "由配置 Schema 自动生成。请至少填写一个 [nodes.<id>] 节点后启动。",
		Sections: []Section{
			{
				Key:         "server",
				Description: "HTTP API 服务配置",
				Fields: []Field{
					{
						Key:         "listen",
						Type:        "string",
						Default:     DefaultListen,
						Description: "HTTP API 监听地址",
						Constraint:  "host:port",
					},
					{
						Key:         "allow_origin",
						Type:        "string",
						Default:     DefaultAllowOrigin,
						Description: "可选，允许跨域读取的站点（如 https://status.example.org 或 *）",
					},
				},
			},
			{
				Key:         "monitor",
				Description: "探针采集周期与超时配置",
				Fields: []Field{
					{
						Key:         "interval",
						Type:        "duration",
						Default:     DefaultInterval,
						Description: "单节点采集周期",
						Constraint:  "1s 至 5m，必须为整秒",
					},
					{
						Key:         "timeout",
						Type:        "duration",
						Default:     DefaultTimeout,
						Description: "单轮采集超时时间",
						Constraint:  ">= 1ms 且严格小于 interval",
					},
				},
			},
			{
				Key:         "easytier",
				Description: "受管 EasyTier Core 进程配置",
				Fields: []Field{
					{
						Key:         "core_path",
						Type:        "string",
						Default:     DefaultCorePath,
						Description: "easytier-core 路径；留空时默认使用程序所在目录下的 bin/easytier-core",
					},
					{
						Key:         "rpc",
						Type:        "string",
						Default:     DefaultCoreRPC,
						Description: "EasyTier Core 本地 RPC 监听地址",
						Constraint:  "仅允许回环 IP:port",
					},
					{
						Key:         "runtime_dir",
						Type:        "string",
						Default:     DefaultRuntimeDir,
						Description: "派生实例配置的输出目录；留空时默认位于 storage.path 同级目录下的 instances/",
					},
				},
			},
			{
				Key:         "storage",
				Description: "历史数据存储配置（SQLite WAL）",
				Fields: []Field{
					{
						Key:         "path",
						Type:        "string",
						Default:     DefaultStoragePath,
						Description: "SQLite 数据库文件路径；相对路径以本配置文件所在目录为基准",
					},
				},
			},
			{
				Key:            "sources",
				Description:    "外部网络名前缀到公开分类标签的映射（按最长前缀匹配；留空则全部归入“其他”）",
				ExampleComment: `"prefix-" = "自定义分类"`,
			},
			{
				Key:         "nodes",
				Description: "被监控节点列表，每个节点使用独立的 [nodes.<id>] 表",
				EntryTable: &EntryTable{
					ExampleKey:  "example",
					KeyPattern:  "^[a-z0-9][a-z0-9_-]{0,47}$",
					Description: "id 用于历史数据主键关联，请勿轻易修改或复用",
					Fields: []Field{
						{
							Key:         "name",
							Type:        "string",
							Default:     "",
							Required:    true,
							Description: "公开显示名称",
						},
						{
							Key:         "uri",
							Type:        "string",
							Default:     "",
							Required:    true,
							Description: "目标节点连接地址，例如 tcp://node.example.org:11010",
						},
						{
							Key:         "network_name",
							Type:        "string",
							Default:     "",
							Description: "可选；填写后进入同网完整监测（含版本与外网负载），留空则以匿名基础模式仅监测通断/延迟/丢包/协议",
						},
						{
							Key:         "network_secret",
							Type:        "string",
							Default:     "",
							Sensitive:   true,
							Description: "可选，同网完整模式的组网密码（需配合 network_name；建议保持配置文件权限为 0600）",
						},
						{
							Key:         "peer_public_key",
							Type:        "string",
							Default:     "",
							Description: "可选，目标节点的 32 字节 Base64 公钥；填写后自动启用 EasyTier 安全模式并校验公钥",
						},
						{
							Key:         "tcp_ping",
							Type:        "string",
							Default:     "",
							Description: "可选，独立 TCP 握手探测地址（host:port）",
						},
					},
				},
			},
		},
	}
}

// RenderDefaultTOML renders a documented default config.toml directly from DefaultSchema.
func RenderDefaultTOML() []byte {
	return DefaultSchema().RenderTOML()
}

// RenderTOML renders a schema into a clean, self-documenting TOML configuration file.
func (s Schema) RenderTOML() []byte {
	var buf bytes.Buffer
	if s.Title != "" {
		fmt.Fprintf(&buf, "# %s\n", s.Title)
	}
	if s.Summary != "" {
		fmt.Fprintf(&buf, "# %s\n", s.Summary)
	}

	for _, sec := range s.Sections {
		buf.WriteByte('\n')
		if sec.Description != "" {
			fmt.Fprintf(&buf, "# %s\n", sec.Description)
		}

		if sec.EntryTable != nil {
			if sec.EntryTable.Description != "" {
				fmt.Fprintf(&buf, "# %s（格式: %s）\n", sec.EntryTable.Description, sec.EntryTable.KeyPattern)
			}
			fmt.Fprintf(&buf, "[%s.%s]\n", sec.Key, formatTOMLKey(sec.EntryTable.ExampleKey))
			writeFields(&buf, sec.EntryTable.Fields)
			continue
		}

		fmt.Fprintf(&buf, "[%s]\n", formatTOMLKey(sec.Key))
		if len(sec.Fields) > 0 {
			writeFields(&buf, sec.Fields)
		}
		if sec.ExampleComment != "" {
			fmt.Fprintf(&buf, "# 示例: %s\n", sec.ExampleComment)
		}
	}

	return buf.Bytes()
}

func writeFields(buf *bytes.Buffer, fields []Field) {
	for _, f := range fields {
		var comment strings.Builder
		if f.Required {
			comment.WriteString("[必填] ")
		}
		comment.WriteString(f.Description)
		if f.Constraint != "" {
			comment.WriteString("（")
			comment.WriteString(f.Constraint)
			comment.WriteString("）")
		}
		fmt.Fprintf(buf, "# %s\n", comment.String())
		fmt.Fprintf(buf, "%s = %s\n", formatTOMLKey(f.Key), formatTOMLValue(f.Default))
	}
}

func formatTOMLKey(k string) string {
	if k != "" && isBareTOMLKey(k) {
		return k
	}
	return strconv.Quote(k)
}

func isBareTOMLKey(k string) bool {
	for _, r := range k {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func formatTOMLValue(v any) string {
	switch x := v.(type) {
	case string:
		return strconv.Quote(x)
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	default:
		return strconv.Quote(fmt.Sprint(v))
	}
}
