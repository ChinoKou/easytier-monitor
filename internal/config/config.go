package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/ChinoKou/easytier-monitor/internal/model"
)

// Config represents the validated runtime configuration loaded from config.toml.
type Config struct {
	Server   ServerConfig      `toml:"server"`
	Monitor  MonitorConfig     `toml:"monitor"`
	EasyTier EasyTierConfig    `toml:"easytier"`
	Storage  StorageConfig     `toml:"storage"`
	Sources  map[string]string `toml:"sources"`
	Nodes    map[string]Node   `toml:"nodes"`

	// Derived runtime values (never serialized).
	Interval time.Duration `toml:"-"`
	Timeout  time.Duration `toml:"-"`
	BaseDir  string        `toml:"-"`
}

type ServerConfig struct {
	Listen      string `toml:"listen"`
	AllowOrigin string `toml:"allow_origin"`
}

type MonitorConfig struct {
	Interval string `toml:"interval"`
	Timeout  string `toml:"timeout"`
}

type EasyTierConfig struct {
	CorePath   string `toml:"core_path"`
	RPC        string `toml:"rpc"`
	RuntimeDir string `toml:"runtime_dir"`
}

type StorageConfig struct {
	Path string `toml:"path"`
}

type Node struct {
	Name          string `toml:"name"`
	URI           string `toml:"uri"`
	NetworkName   string `toml:"network_name"`
	NetworkSecret string `toml:"network_secret"`
	PeerPublicKey string `toml:"peer_public_key"`
	TCPPing       string `toml:"tcp_ping"`
}

// Mode returns ModeFull when network_name is configured, otherwise ModeBasic.
func (n Node) Mode() model.ProbeMode {
	if strings.TrimSpace(n.NetworkName) != "" {
		return model.ModeFull
	}
	return model.ModeBasic
}

// Defaults returns a Config pre-populated with schema defaults.
func Defaults() Config {
	return Config{
		Server: ServerConfig{
			Listen:      DefaultListen,
			AllowOrigin: DefaultAllowOrigin,
		},
		Monitor: MonitorConfig{
			Interval: DefaultInterval,
			Timeout:  DefaultTimeout,
		},
		EasyTier: EasyTierConfig{
			CorePath:   DefaultCorePath,
			RPC:        DefaultCoreRPC,
			RuntimeDir: DefaultRuntimeDir,
		},
		Storage: StorageConfig{
			Path: DefaultStoragePath,
		},
		Sources: map[string]string{},
		Nodes:   map[string]Node{},
	}
}

// Init writes a schema-rendered default config.toml without overwriting an existing file.
func Init(path string) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(RenderDefaultTOML())
	return errors.Join(writeErr, f.Close())
}

// Load reads, parses, resolves paths, and validates a config.toml file.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	baseDir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return Config{}, err
	}
	return Parse(raw, baseDir)
}

// ErrNeedsSetup indicates that config.toml still contains the unedited default template.
var ErrNeedsSetup = errors.New("configuration needs setup")

// InvalidError marks a TOML syntax or validation error in config.toml
// (as opposed to an I/O or OS error).
type InvalidError struct {
	Err error
}

func (e *InvalidError) Error() string { return e.Err.Error() }
func (e *InvalidError) Unwrap() error { return e.Err }

// IsInvalid reports whether err is a configuration syntax or validation error.
func IsInvalid(err error) bool {
	var target *InvalidError
	return errors.As(err, &target)
}

// Parse decodes TOML bytes using baseDir to resolve relative paths.
func Parse(raw []byte, baseDir string) (Config, error) {
	cfg := Defaults()
	dec := toml.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, &InvalidError{Err: formatTOMLError(err)}
	}
	cfg.BaseDir = baseDir
	if err := cfg.normalizeAndValidate(); err != nil {
		return Config{}, &InvalidError{Err: err}
	}
	return cfg, nil
}

// SortedNodeIDs returns configured node IDs in deterministic alphabetical order.
func (c Config) SortedNodeIDs() []string {
	return slices.Sorted(maps.Keys(c.Nodes))
}

// Secrets returns all unique non-empty network secrets for log redaction.
func (c Config) Secrets() []string {
	seen := make(map[string]struct{})
	var out []string
	for _, id := range c.SortedNodeIDs() {
		sec := c.Nodes[id].NetworkSecret
		if sec == "" {
			continue
		}
		if _, ok := seen[sec]; !ok {
			seen[sec] = struct{}{}
			out = append(out, sec)
		}
	}
	return out
}

func formatTOMLError(err error) error {
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) && len(strict.Errors) > 0 {
		var keys []string
		for _, e := range strict.Errors {
			row, col := e.Position()
			keys = append(keys, fmt.Sprintf("%s (line %d:%d)", strings.Join(e.Key(), "."), row, col))
		}
		return fmt.Errorf("unknown TOML field(s): %s", strings.Join(keys, ", "))
	}
	var decode *toml.DecodeError
	if errors.As(err, &decode) {
		row, col := decode.Position()
		return fmt.Errorf("invalid TOML at line %d:%d", row, col)
	}
	return errors.New("invalid TOML configuration")
}

var (
	validNodeID  = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,47}$`)
	reservedName = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)
)

func (c *Config) normalizeAndValidate() error {
	var err error
	c.Interval, err = time.ParseDuration(c.Monitor.Interval)
	if err != nil || c.Interval < time.Second || c.Interval > 5*time.Minute || c.Interval%time.Second != 0 {
		return errors.New("monitor.interval must be 1..300 whole seconds")
	}
	c.Timeout, err = time.ParseDuration(c.Monitor.Timeout)
	if err != nil || c.Timeout < time.Millisecond || c.Timeout >= c.Interval {
		return errors.New("monitor.timeout must be >=1ms and strictly less than monitor.interval")
	}

	if !validAddr(c.EasyTier.RPC, true) {
		return errors.New("easytier.rpc requires a loopback IP:port (e.g. 127.0.0.1:15888)")
	}
	if !validAddr(c.Server.Listen, false) {
		return errors.New("server.listen requires a valid host:port")
	}
	if addressesConflict(c.Server.Listen, c.EasyTier.RPC) {
		return errors.New("server.listen conflicts with easytier.rpc")
	}

	if origin := c.Server.AllowOrigin; origin != "" && origin != "*" {
		u, parseErr := url.Parse(origin)
		if parseErr != nil || u.Host == "" || u.User != nil || origin != u.Scheme+"://"+u.Host || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("invalid server.allow_origin (expected http(s)://host[:port] or *)")
		}
	}

	if strings.TrimSpace(c.Storage.Path) == "" {
		return errors.New("storage.path is required")
	}
	c.Storage.Path = resolvePath(c.BaseDir, c.Storage.Path)

	if strings.TrimSpace(c.EasyTier.RuntimeDir) == "" {
		c.EasyTier.RuntimeDir = filepath.Join(filepath.Dir(c.Storage.Path), "instances")
	} else {
		c.EasyTier.RuntimeDir = resolvePath(c.BaseDir, c.EasyTier.RuntimeDir)
	}
	if strings.ContainsRune(c.EasyTier.RuntimeDir, ',') {
		return errors.New("easytier.runtime_dir cannot contain ',' (EasyTier -c treats comma as delimiter)")
	}

	if strings.TrimSpace(c.EasyTier.CorePath) == "" {
		exe, exeErr := os.Executable()
		if exeErr != nil {
			return fmt.Errorf("resolve executable path: %w", exeErr)
		}
		c.EasyTier.CorePath = filepath.Join(filepath.Dir(exe), "bin", "easytier-core")
		if runtime.GOOS == "windows" {
			c.EasyTier.CorePath += ".exe"
		}
	} else {
		c.EasyTier.CorePath = resolvePath(c.BaseDir, c.EasyTier.CorePath)
	}

	if len(c.Nodes) == 0 {
		return fmt.Errorf("%w: configure at least one [nodes.<id>] entry", ErrNeedsSetup)
	}
	if len(c.Nodes) == 1 {
		if ex, ok := c.Nodes["example"]; ok &&
			(strings.TrimSpace(ex.Name) == "" || strings.TrimSpace(ex.URI) == "") {
			return fmt.Errorf("%w: 默认示例节点 [nodes.example] 尚未填写必填项", ErrNeedsSetup)
		}
	}
	for _, id := range c.SortedNodeIDs() {
		n := c.Nodes[id]
		if !validNodeID.MatchString(id) || reservedName.MatchString(id) {
			return fmt.Errorf("invalid node id %q", id)
		}
		if strings.TrimSpace(n.Name) == "" {
			return fmt.Errorf("nodes.%s.name is required", id)
		}
		if strings.TrimSpace(n.URI) == "" {
			return fmt.Errorf("nodes.%s.uri is required", id)
		}
		if strings.TrimSpace(n.NetworkName) == "" && n.NetworkSecret != "" {
			return fmt.Errorf("nodes.%s.network_secret requires network_name", id)
		}
		u, parseErr := url.Parse(n.URI)
		if parseErr != nil || u.Scheme == "" || u.Hostname() == "" || u.User != nil {
			return fmt.Errorf("invalid nodes.%s.uri", id)
		}
		if n.PeerPublicKey != "" {
			key, decErr := base64.StdEncoding.DecodeString(n.PeerPublicKey)
			if decErr != nil || len(key) != 32 {
				return fmt.Errorf("invalid nodes.%s.peer_public_key (expected 32-byte base64)", id)
			}
		}
		if n.TCPPing != "" && !validAddr(n.TCPPing, false) {
			return fmt.Errorf("invalid nodes.%s.tcp_ping", id)
		}
	}

	for prefix, label := range c.Sources {
		if prefix == "" || label == "" {
			return errors.New("sources entries require non-empty prefix and label")
		}
	}
	return nil
}

func resolvePath(baseDir, p string) string {
	if filepath.IsAbs(p) || baseDir == "" {
		return p
	}
	return filepath.Join(baseDir, p)
}

func validAddr(addr string, loopbackOnly bool) bool {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil || host == "" {
		return false
	}
	port, err := strconv.ParseUint(portStr, 10, 16)
	if err != nil || port == 0 {
		return false
	}
	if loopbackOnly {
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
	return true
}

func addressesConflict(listenAddr, rpcAddr string) bool {
	if listenAddr == rpcAddr {
		return true
	}
	lh, lp, err1 := net.SplitHostPort(listenAddr)
	rh, rp, err2 := net.SplitHostPort(rpcAddr)
	if err1 != nil || err2 != nil || lp != rp {
		return false
	}
	lip := net.ParseIP(lh)
	rip := net.ParseIP(rh)
	if lip == nil || rip == nil {
		return strings.EqualFold(lh, rh)
	}
	if lip.Equal(rip) {
		return true
	}
	// Wildcard listen address (0.0.0.0 or ::) conflicts with loopback on the same port.
	if lip.IsUnspecified() {
		if lip.To4() != nil {
			return rip.To4() != nil
		}
		return true
	}
	return false
}
