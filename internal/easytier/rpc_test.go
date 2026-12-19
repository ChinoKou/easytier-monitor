package easytier

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/ChinoKou/easytier-monitor/internal/config"
	"github.com/ChinoKou/easytier-monitor/internal/model"
)

func TestDecodeRPCError(t *testing.T) {
	// Build error.Error{ ExecuteError{ error_message: "instance missing" } }
	inner := protowire.AppendTag(nil, 1, protowire.BytesType)
	inner = protowire.AppendString(inner, "instance missing")
	outer := protowire.AppendTag(nil, 6, protowire.BytesType)
	outer = protowire.AppendBytes(outer, inner)

	if got := decodeRPCError(outer); got != "execute_error: instance missing" {
		t.Fatalf("decodeRPCError = %q", got)
	}

	// Build error.Error{ InvalidMethodIndex{ service_name: "PeerManageRpc", method_index: 99 } }
	im := protowire.AppendTag(nil, 1, protowire.BytesType)
	im = protowire.AppendString(im, "PeerManageRpc")
	im = protowire.AppendTag(im, 2, protowire.VarintType)
	im = protowire.AppendVarint(im, 99)
	outer2 := protowire.AppendTag(nil, 2, protowire.BytesType)
	outer2 = protowire.AppendBytes(outer2, im)

	if got := decodeRPCError(outer2); !strings.Contains(got, "PeerManageRpc") || !strings.Contains(got, "99") {
		t.Fatalf("decodeRPCError(invalid_method_index) = %q", got)
	}
}

func TestClientReadIdleZeroLoadAndConnectionReuse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var accepted atomic.Int32
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			go serveFakeRPC(conn, func(method uint32) (proto.Message, []byte) {
				switch method {
				case methodListPeer:
					return &Peers{PeerInfos: []*Peer{{
						PeerId: 42,
						Conns: []*Connection{{
							ConnId:   "conn-1",
							IsClient: true,
							Tunnel:   &Tunnel{TunnelType: "tcp"},
							Stats:    &ConnectionStats{LatencyUs: 12500},
							LossRate: 0.01,
						}},
					}}}, nil
				case methodListRoute:
					return &Routes{Routes: []*Route{{PeerId: 42, Version: "2.7.1"}}}, nil
				case methodGetSummary:
					// Empty info_map simulates an online idle relay with 0 foreign networks.
					return &Summaries{Summary: &Summary{InfoMap: map[uint32]*Counts{}}}, nil
				case methodListGlobalForeign:
					return &Global{ForeignNetworks: map[uint32]*Networks{}}, nil
				default:
					return nil, nil
				}
			})
		}
	}()

	client := NewClient(ln.Addr().String())
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	for range 2 {
		obs, err := client.Read(ctx, "node1", model.ModeFull)
		if err != nil {
			t.Fatalf("Read failed: %v", err)
		}
		if !obs.Connected || !obs.RouteFound {
			t.Fatalf("expected connected + route found: %+v", obs)
		}
		if obs.Version != "2.7.1" || obs.Protocol != "tcp" || obs.LatencyUS != 12500 {
			t.Fatalf("unexpected observation metadata: %+v", obs)
		}
		if obs.Counts == nil || obs.Counts.NetworkCount != 0 || obs.Counts.PeerCount != 0 {
			t.Fatalf("expected non-nil zero Counts for idle node, got %+v", obs.Counts)
		}
	}

	// All 8 sequential RPC calls across 2 Read() rounds should reuse 1 TCP connection.
	if got := accepted.Load(); got != 1 {
		t.Fatalf("expected 1 pooled TCP connection, server accepted %d", got)
	}
}

func TestClientReadBasicModeQueriesOnlyListPeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var rpcCount atomic.Int32
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		serveFakeRPC(conn, func(method uint32) (proto.Message, []byte) {
			rpcCount.Add(1)
			if method != methodListPeer {
				t.Errorf("basic mode must not call method %d", method)
			}
			return &Peers{PeerInfos: []*Peer{{
				PeerId: 7,
				Conns: []*Connection{{
					ConnId:   "c-basic",
					IsClient: true,
					Tunnel:   &Tunnel{TunnelType: "tcp"},
					Stats:    &ConnectionStats{LatencyUs: 25000},
					LossRate: 0.02,
				}},
			}}}, nil
		})
	}()

	client := NewClient(ln.Addr().String())
	defer client.Close()

	obs, err := client.Read(context.Background(), "pub1", model.ModeBasic)
	if err != nil {
		t.Fatalf("Read(ModeBasic) failed: %v", err)
	}
	if !obs.Connected || obs.Protocol != "tcp" || obs.LatencyUS != 25000 || obs.Counts != nil {
		t.Fatalf("unexpected basic observation: %+v", obs)
	}
	if got := rpcCount.Load(); got != 1 {
		t.Fatalf("expected exactly 1 RPC (ListPeer) in basic mode, got %d", got)
	}
}

func TestRedactingLogWriter(t *testing.T) {
	var out bytes.Buffer
	logger := log.New(&out, "", 0)
	w := newRedactingLogWriter(logger, "[core] ", []string{"top-secret-123"})

	_, _ = w.Write([]byte("connected with secret=top-secret-123\npartial "))
	_, _ = w.Write([]byte("top-secret-123 line"))
	w.Flush()

	text := out.String()
	if strings.Contains(text, "top-secret-123") {
		t.Fatalf("secret leaked into logs: %q", text)
	}
	if strings.Count(text, "[REDACTED]") != 2 {
		t.Fatalf("expected 2 redactions, got: %q", text)
	}
}

func TestInstanceEncodeTOMLFormatAndFlags(t *testing.T) {
	inst := Instance{
		ID:            "node1",
		Mode:          model.ModeFull,
		URI:           "https://discovery.example.org/",
		NetworkName:   "example-net",
		NetworkSecret: "s3cr3t",
		PeerPublicKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
	}
	raw, err := inst.EncodeTOML()
	if err != nil {
		t.Fatalf("EncodeTOML failed: %v", err)
	}
	text := string(raw)
	if strings.Contains(text, "'") {
		t.Fatalf("expected double-quoted TOML strings, got single quotes:\n%s", text)
	}

	// Verify logical section order: top-level -> [network_identity] -> [secure_mode] -> [[peer]] -> [flags].
	idxNet := strings.Index(text, "[network_identity]")
	idxSec := strings.Index(text, "[secure_mode]")
	idxPeer := strings.Index(text, "[[peer]]")
	idxFlags := strings.Index(text, "[flags]")
	if !(idxNet > 0 && idxNet < idxSec && idxSec < idxPeer && idxPeer < idxFlags) {
		t.Fatalf("unexpected section order:\n%s", text)
	}

	// Must parse cleanly as valid TOML.
	var parsed map[string]any
	if err := toml.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("EncodeTOML produced invalid TOML: %v\n%s", err, text)
	}
	flags := parsed["flags"].(map[string]any)
	for _, k := range []string{"no_tun", "private_mode", "disable_p2p", "disable_upnp", "disable_relay_data"} {
		if flags[k] != true {
			t.Errorf("expected flags.%s = true, got %v", k, flags[k])
		}
	}
	if flags["multi_thread"] != false {
		t.Errorf("expected flags.multi_thread = false, got %v", flags["multi_thread"])
	}
	if flags["relay_network_whitelist"] != "" {
		t.Errorf("expected flags.relay_network_whitelist = \"\", got %v", flags["relay_network_whitelist"])
	}

	// Basic mode derived through DeriveRuntime must generate isolated ephemeral identity and private_mode=false.
	cfg := config.Defaults()
	cfg.Nodes["pub"] = config.Node{Name: "Pub", URI: "tcp://1.2.3.4:11010"}
	rt := DeriveRuntime(cfg, nil)
	if len(rt.Instances) != 1 || rt.Instances[0].Mode != model.ModeBasic {
		t.Fatalf("expected 1 ModeBasic instance, got %+v", rt.Instances)
	}
	basicInst := rt.Instances[0]
	if !strings.HasPrefix(basicInst.NetworkName, "etm-probe-pub-") || basicInst.NetworkSecret == "" {
		t.Fatalf("expected isolated probe identity, got name=%q secret=%q", basicInst.NetworkName, basicInst.NetworkSecret)
	}
	basicRaw, err := basicInst.EncodeTOML()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(basicRaw), "[secure_mode]") {
		t.Fatalf("expected [secure_mode] omitted when disabled:\n%s", string(basicRaw))
	}
	var basicParsed map[string]any
	if err := toml.Unmarshal(basicRaw, &basicParsed); err != nil {
		t.Fatal(err)
	}
	if basicParsed["flags"].(map[string]any)["private_mode"] != false {
		t.Fatalf("expected private_mode=false for ModeBasic")
	}
}

func serveFakeRPC(conn net.Conn, handler func(method uint32) (proto.Message, []byte)) {
	defer conn.Close()
	for {
		var hdr [20]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		payloadLen := binary.LittleEndian.Uint32(hdr[16:20])
		buf := make([]byte, payloadLen)
		if _, err := io.ReadFull(conn, buf); err != nil {
			return
		}
		var reqPkt Packet
		if err := proto.Unmarshal(buf, &reqPkt); err != nil {
			return
		}

		msg, rpcErr := handler(reqPkt.Method.GetMethodIndex())
		var respBytes []byte
		if msg != nil {
			respBytes, _ = proto.Marshal(msg)
		}
		env, _ := proto.Marshal(&Response{Response: respBytes, Error: rpcErr})

		// Split response into 2 pieces to exercise fragment reassembly as well.
		mid := len(env) / 2
		chunks := [][]byte{env[:mid], env[mid:]}
		for i, chunk := range chunks {
			pkt, _ := proto.Marshal(&Packet{
				TransactionId: reqPkt.TransactionId,
				IsRequest:     false,
				TotalPieces:   uint32(len(chunks)),
				PieceIdx:      uint32(i),
				Body:          chunk,
				Compression:   &Compression{Algo: 1, AcceptedAlgo: 1},
			})
			frame := make([]byte, 20+len(pkt))
			binary.LittleEndian.PutUint32(frame[0:4], uint32(16+len(pkt)))
			frame[12] = 9 // PacketType::RpcResp
			frame[14] = 1
			binary.LittleEndian.PutUint32(frame[16:20], uint32(len(pkt)))
			copy(frame[20:], pkt)
			if _, err := conn.Write(frame); err != nil {
				return
			}
		}
	}
}
