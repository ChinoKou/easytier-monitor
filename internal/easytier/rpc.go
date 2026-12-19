package easytier

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/ChinoKou/easytier-monitor/internal/model"
)

// PeerManageRpc method indexes are one-based, matching EasyTier v2.7.1 api_instance.proto.
const (
	methodListPeer          = 1
	methodListRoute         = 3
	methodListGlobalForeign = 6
	methodGetSummary        = 8
)

const (
	maxFrameBytes    = 1 << 20
	maxResponseBytes = 16 << 20
	maxPieces        = 16384
	defaultPoolSize  = 4
)

// Observation is a point-in-time snapshot read from a managed EasyTier instance.
type Observation struct {
	Connected    bool
	RouteFound   bool
	ConnectionID string
	Version      string
	Protocol     string
	LatencyUS    uint64
	Loss         float32
	Counts       *Counts
	Networks     []*Network
}

// Client speaks EasyTier's local TCP RPC protocol and pools idle loopback connections.
type Client struct {
	address string
	dialer  net.Dialer

	mu     sync.Mutex
	closed bool
	idle   []net.Conn
	max    int
}

// NewClient creates a pooled EasyTier local RPC client targeting address.
func NewClient(address string) *Client {
	return &Client{
		address: address,
		max:     defaultPoolSize,
	}
}

// Close closes all cached idle RPC connections.
func (c *Client) Close() error {
	c.mu.Lock()
	c.closed = true
	conns := c.idle
	c.idle = nil
	c.mu.Unlock()

	var errs []error
	for _, conn := range conns {
		errs = append(errs, conn.Close())
	}
	return errors.Join(errs...)
}

func (c *Client) acquire(ctx context.Context) (net.Conn, bool, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, false, errors.New("RPC client closed")
	}
	if n := len(c.idle); n > 0 {
		conn := c.idle[n-1]
		c.idle = c.idle[:n-1]
		c.mu.Unlock()
		return conn, true, nil
	}
	c.mu.Unlock()

	conn, err := c.dialer.DialContext(ctx, "tcp", c.address)
	if err != nil {
		return nil, false, err
	}
	return conn, false, nil
}

func (c *Client) release(conn net.Conn) {
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return
	}
	c.mu.Lock()
	if c.closed || len(c.idle) >= c.max {
		c.mu.Unlock()
		_ = conn.Close()
		return
	}
	c.idle = append(c.idle, conn)
	c.mu.Unlock()
}

var txSequence atomic.Int64

func (c *Client) call(ctx context.Context, instance string, method uint32, out proto.Message) error {
	conn, reused, err := c.acquire(ctx)
	if err != nil {
		return err
	}
	err = c.roundTrip(ctx, conn, instance, method, out)
	if err == nil {
		c.release(conn)
		return nil
	}
	_ = conn.Close()

	// If a pooled idle connection was closed by the server, retry once with a fresh dial.
	if reused && ctx.Err() == nil {
		conn, err = c.dialer.DialContext(ctx, "tcp", c.address)
		if err != nil {
			return err
		}
		if err = c.roundTrip(ctx, conn, instance, method, out); err == nil {
			c.release(conn)
			return nil
		}
		_ = conn.Close()
	}
	return err
}

func (c *Client) roundTrip(ctx context.Context, conn net.Conn, instance string, method uint32, out proto.Message) error {
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(5 * time.Second)
	}
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}

	// Ensure context cancellation immediately unblocks reads/writes without leaving a dead deadline.
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	query, err := proto.Marshal(&Query{
		Instance: &Identifier{Selector: &Selector{Name: instance}},
	})
	if err != nil {
		return err
	}
	req, err := proto.Marshal(&Request{
		Request:   query,
		TimeoutMs: int32(max(1, time.Until(deadline).Milliseconds())),
	})
	if err != nil {
		return err
	}
	tx := txSequence.Add(1)
	packet, err := proto.Marshal(&Packet{
		TransactionId: tx,
		IsRequest:     true,
		TotalPieces:   1,
		Body:          req,
		Method: &DescriptorInfo{
			ProtoName:   "PeerManageRpc",
			ServiceName: "PeerManageRpc",
			MethodIndex: method,
		},
		Compression: &Compression{Algo: 1, AcceptedAlgo: 1},
	})
	if err != nil {
		return err
	}

	frame := encodeRequestFrame(packet)
	if _, err := conn.Write(frame); err != nil {
		return err
	}
	return readResponse(conn, tx, out)
}

func encodeRequestFrame(packet []byte) []byte {
	// 4-byte TCP frame length followed by the 16-byte EasyTier peer manager header.
	frame := make([]byte, 20+len(packet))
	binary.LittleEndian.PutUint32(frame[0:4], uint32(16+len(packet)))
	frame[12] = 8 // PacketType::RpcReq
	frame[14] = 1
	binary.LittleEndian.PutUint32(frame[16:20], uint32(len(packet)))
	copy(frame[20:], packet)
	return frame
}

func readResponse(r io.Reader, tx int64, out proto.Message) error {
	var (
		body  []byte
		total uint32
	)
	for i := uint32(0); ; i++ {
		var hdr [20]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return err
		}
		frameLen := binary.LittleEndian.Uint32(hdr[0:4])
		payloadLen := binary.LittleEndian.Uint32(hdr[16:20])
		if frameLen <= 16 || frameLen > maxFrameBytes || hdr[12] != 9 || payloadLen != frameLen-16 {
			return errors.New("invalid RPC frame header")
		}
		buf := make([]byte, payloadLen)
		if _, err := io.ReadFull(r, buf); err != nil {
			return err
		}
		var p Packet
		if err := proto.Unmarshal(buf, &p); err != nil {
			return fmt.Errorf("decode RPC packet: %w", err)
		}
		if i == 0 {
			total = p.TotalPieces
		}
		if p.IsRequest ||
			p.TransactionId != tx ||
			p.PieceIdx != i ||
			total == 0 ||
			total > maxPieces ||
			total != p.TotalPieces ||
			p.Compression.GetAlgo() > 1 ||
			len(body)+len(p.Body) > maxResponseBytes {
			return errors.New("invalid RPC response fragments")
		}
		body = append(body, p.Body...)
		if i+1 == total {
			break
		}
	}

	var result Response
	if err := proto.Unmarshal(body, &result); err != nil {
		return fmt.Errorf("decode RPC response envelope: %w", err)
	}
	if result.Error != nil {
		return fmt.Errorf("core RPC error: %s", decodeRPCError(result.Error))
	}
	return (proto.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(result.Response, out)
}

// Read inspects a single managed EasyTier instance according to mode.
// In ModeBasic only ListPeer is queried (direct connection reachability, latency,
// loss, protocol). In ModeFull it additionally queries ListRoute and foreign
// network load tables. If the direct peer is connected but a subsequent metadata
// RPC fails, Read returns the partial Observation (Connected=true) alongside err.
func (c *Client) Read(ctx context.Context, instanceID string, mode model.ProbeMode) (Observation, error) {
	var o Observation

	var peers Peers
	if err := c.call(ctx, instanceID, methodListPeer, &peers); err != nil {
		return o, fmt.Errorf("ListPeer: %w", err)
	}

	target, ok, err := selectDirectPeer(&peers, &o)
	if err != nil {
		return Observation{}, err
	}
	if !ok || mode != model.ModeFull {
		return o, nil
	}

	var routes Routes
	if err := c.call(ctx, instanceID, methodListRoute, &routes); err != nil {
		return o, fmt.Errorf("ListRoute: %w", err)
	}
	for _, route := range routes.Routes {
		if route.PeerId == target {
			o.RouteFound = true
			o.Version = route.Version
			break
		}
	}

	var stats Summaries
	if err := c.call(ctx, instanceID, methodGetSummary, &stats); err != nil {
		return o, fmt.Errorf("GetForeignNetworkSummary: %w", err)
	}
	counts := stats.Summary.GetInfoMap()[target]

	// If summary has no entry yet and OSPF has not synced this peer's route,
	// load metrics are not ready yet.
	if counts == nil && !o.RouteFound {
		return o, nil
	}

	var global Global
	if err := c.call(ctx, instanceID, methodListGlobalForeign, &global); err != nil {
		return o, fmt.Errorf("ListGlobalForeignNetwork: %w", err)
	}
	networks := global.ForeignNetworks[target].GetForeignNetworks()

	if counts == nil {
		// Summary omitted target while route exists: only treat as zero-load
		// when the global foreign network list also reports zero entries for target.
		if len(networks) == 0 {
			o.Counts = &Counts{}
		}
		return o, nil
	}

	o.Counts = counts
	o.Networks = networks
	return o, nil
}

func selectDirectPeer(peers *Peers, o *Observation) (uint32, bool, error) {
	var target uint32
	for _, peer := range peers.PeerInfos {
		for _, link := range peer.Conns {
			if link.IsClosed || !link.IsClient {
				continue
			}
			if o.Connected && peer.PeerId != target {
				return 0, false, errors.New("ambiguous direct peers")
			}
			us := link.Stats.GetLatencyUs()
			if !o.Connected || o.LatencyUS == 0 || (us > 0 && us < o.LatencyUS) {
				o.Connected = true
				o.ConnectionID = link.ConnId
				target = peer.PeerId
				o.LatencyUS = us
				o.Loss = link.LossRate
				o.Protocol = link.Tunnel.GetTunnelType()
			}
		}
	}
	return target, o.Connected, nil
}
