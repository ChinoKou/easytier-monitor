package easytier

import (
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

// decodeRPCError decodes EasyTier's error.Error protobuf wire bytes without
// requiring regenerating wire.pb.go.
//
// Wire layout (error.proto):
//
//	1: OtherError { 1: string error_message }
//	2: InvalidMethodIndex { 1: string service_name, 2: uint32 method_index }
//	3: InvalidService { 1: string service_name }
//	4: ProstDecodeError {}
//	5: ProstEncodeError {}
//	6: ExecuteError { 1: string error_message }
//	7: MalformatRpcPacket { 1: string error_message }
//	8: Timeout { 1: string error_message }
func decodeRPCError(raw []byte) string {
	b := raw
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		if typ != protowire.BytesType {
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				break
			}
			b = b[m:]
			continue
		}
		payload, m := protowire.ConsumeBytes(b)
		if m < 0 {
			break
		}
		b = b[m:]

		switch num {
		case 1:
			return formatKind("other_error", decodeSingleString(payload, 1))
		case 2:
			svc, idx := decodeInvalidMethodIndex(payload)
			return fmt.Sprintf("invalid_method_index(service=%q, index=%d)", svc, idx)
		case 3:
			return formatKind("invalid_service", decodeSingleString(payload, 1))
		case 4:
			return "prost_decode_error"
		case 5:
			return "prost_encode_error"
		case 6:
			return formatKind("execute_error", decodeSingleString(payload, 1))
		case 7:
			return formatKind("malformat_rpc_packet", decodeSingleString(payload, 1))
		case 8:
			return formatKind("timeout", decodeSingleString(payload, 1))
		}
	}
	return "unknown core RPC error"
}

func formatKind(kind, msg string) string {
	if msg == "" {
		return kind
	}
	return kind + ": " + msg
}

func decodeSingleString(raw []byte, want protowire.Number) string {
	b := raw
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return ""
		}
		b = b[n:]
		if num == want && typ == protowire.BytesType {
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return ""
			}
			return s
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return ""
		}
		b = b[m:]
	}
	return ""
}

func decodeInvalidMethodIndex(raw []byte) (string, uint64) {
	var svc string
	var idx uint64
	b := raw
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			break
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return svc, idx
			}
			svc = s
			b = b[m:]
		case num == 2 && typ == protowire.VarintType:
			v, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return svc, idx
			}
			idx = v
			b = b[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return svc, idx
			}
			b = b[m:]
		}
	}
	return svc, idx
}
