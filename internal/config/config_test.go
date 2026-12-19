package config

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"

	"github.com/ChinoKou/easytier-monitor/internal/model"
)

// TestSchemaMatchesConfigStruct guarantees that the declarative Schema and the
// Config/Node structs never drift out of sync.
func TestSchemaMatchesConfigStruct(t *testing.T) {
	schema := DefaultSchema()

	secByKey := make(map[string]Section, len(schema.Sections))
	for _, s := range schema.Sections {
		secByKey[s.Key] = s
	}

	cfgType := reflect.TypeFor[Config]()
	for i := range cfgType.NumField() {
		f := cfgType.Field(i)
		tag := f.Tag.Get("toml")
		if tag == "" || tag == "-" {
			continue
		}
		sec, ok := secByKey[tag]
		if !ok {
			t.Fatalf("Config field %q (toml:%q) missing from DefaultSchema()", f.Name, tag)
		}

		switch f.Type.Kind() {
		case reflect.Struct:
			assertStructMatchesFields(t, f.Type, sec.Fields)
		case reflect.Map:
			if f.Type.Elem().Kind() == reflect.Struct {
				if sec.EntryTable == nil {
					t.Fatalf("section %q missing EntryTable in DefaultSchema()", tag)
				}
				assertStructMatchesFields(t, f.Type.Elem(), sec.EntryTable.Fields)
			}
		}
	}
}

func assertStructMatchesFields(t *testing.T, typ reflect.Type, fields []Field) {
	t.Helper()
	fieldSet := make(map[string]bool, len(fields))
	for _, f := range fields {
		fieldSet[f.Key] = true
	}
	structSet := make(map[string]bool)
	for i := range typ.NumField() {
		sf := typ.Field(i)
		tag := sf.Tag.Get("toml")
		if tag == "" || tag == "-" {
			continue
		}
		structSet[tag] = true
		if !fieldSet[tag] {
			t.Errorf("struct %s field %q (toml:%q) missing from Schema", typ.Name(), sf.Name, tag)
		}
	}
	for k := range fieldSet {
		if !structSet[k] {
			t.Errorf("Schema field %q not present on struct %s", k, typ.Name())
		}
	}
}

func TestRenderDefaultTOMLDecodesStrictly(t *testing.T) {
	raw := RenderDefaultTOML()
	cfg := Defaults()
	dec := toml.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		t.Fatalf("RenderDefaultTOML failed strict decode: %v\n%s", err, string(raw))
	}
	if cfg.Server.Listen != DefaultListen {
		t.Fatalf("unexpected listen default: %q", cfg.Server.Listen)
	}
	ex, ok := cfg.Nodes["example"]
	if !ok {
		t.Fatalf("expected [nodes.example] in default template")
	}
	if len(cfg.Sources) != 0 || ex.Name != "" || ex.URI != "" || ex.NetworkName != "" {
		t.Fatalf("default template must not bake opinionated values: sources=%v example=%+v", cfg.Sources, ex)
	}
}

func TestInitCreatesParentDirsAndRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "conf", "config.toml")

	if err := Init(path); err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if err := Init(path); err == nil {
		t.Fatalf("expected second Init to fail without overwriting existing file")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated config: %v", err)
	}
	if !bytes.Equal(data, RenderDefaultTOML()) {
		t.Fatalf("Init content does not match RenderDefaultTOML")
	}
}

func TestParseValidationAndRuntimeDirDerivation(t *testing.T) {
	baseDir := t.TempDir()
	storageDir := filepath.Join(t.TempDir(), "varlib")
	tomlData := `
[server]
listen = "127.0.0.1:8080"
allow_origin = "https://status.example.org"

[monitor]
interval = "15s"
timeout = "5s"

[easytier]
rpc = "127.0.0.1:15888"

[storage]
path = ` + `"` + filepath.ToSlash(filepath.Join(storageDir, "monitor.db")) + `"` + `

[nodes.node1]
name = "Node One"
uri = "tcp://node1.example.org:11010"
network_name = "example-net"
network_secret = "super-secret"
`
	cfg, err := Parse([]byte(tomlData), baseDir)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	wantRuntime := filepath.Join(storageDir, "instances")
	if cfg.EasyTier.RuntimeDir != wantRuntime {
		t.Fatalf("RuntimeDir = %q, want %q", cfg.EasyTier.RuntimeDir, wantRuntime)
	}
	if secrets := cfg.Secrets(); len(secrets) != 1 || secrets[0] != "super-secret" {
		t.Fatalf("Secrets() = %v, want [super-secret]", secrets)
	}
}

func TestParseRejectsWildcardPortConflictAndNamesUnknownField(t *testing.T) {
	baseDir := t.TempDir()

	conflict := `
[server]
listen = "0.0.0.0:15888"
[easytier]
rpc = "127.0.0.1:15888"
[nodes.a]
name = "A"
uri = "tcp://1.2.3.4:11010"
network_name = "example-net"
`
	if _, err := Parse([]byte(conflict), baseDir); err == nil || !strings.Contains(err.Error(), "conflicts") {
		t.Fatalf("expected wildcard/loopback conflict error, got: %v", err)
	}

	typo := `
[server]
listenn = "127.0.0.1:8080"
[nodes.a]
name = "A"
uri = "tcp://1.2.3.4:11010"
network_name = "example-net"
`
	_, err := Parse([]byte(typo), baseDir)
	if err == nil || !strings.Contains(err.Error(), "server.listenn") {
		t.Fatalf("expected error naming server.listenn, got: %v", err)
	}

	commaDir := `
[easytier]
runtime_dir = "/tmp/bad,dir/instances"
[nodes.a]
name = "A"
uri = "tcp://1.2.3.4:11010"
network_name = "example-net"
`
	if _, err := Parse([]byte(commaDir), baseDir); err == nil || !strings.Contains(err.Error(), ",") {
		t.Fatalf("expected comma runtime_dir error, got: %v", err)
	}
}

func TestParseDualProbeModes(t *testing.T) {
	baseDir := t.TempDir()
	raw := `
[nodes.public_basic]
name = "Public Relay"
uri = "tcp://1.2.3.4:11010"
peer_public_key = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="

[nodes.owned_full]
name = "Owned Relay"
uri = "tcp://5.6.7.8:11010"
network_name = "example-net"
network_secret = "secret"
`
	cfg, err := Parse([]byte(raw), baseDir)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if cfg.Nodes["public_basic"].Mode() != model.ModeBasic {
		t.Fatalf("expected ModeBasic, got %s", cfg.Nodes["public_basic"].Mode())
	}
	if cfg.Nodes["owned_full"].Mode() != model.ModeFull {
		t.Fatalf("expected ModeFull, got %s", cfg.Nodes["owned_full"].Mode())
	}

	secretOnly := `
[nodes.bad]
name = "Bad"
uri = "tcp://1.2.3.4:11010"
network_secret = "orphan-secret"
`
	if _, err := Parse([]byte(secretOnly), baseDir); err == nil || !strings.Contains(err.Error(), "network_secret requires network_name") {
		t.Fatalf("expected secret-without-network error, got %v", err)
	}
}
