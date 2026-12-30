package main

import (
	"encoding/binary"
	"fmt"
)

// Minimal protobuf wire-format encoder/decoder matching /workspace/virtax-src protos.

func appendVarint(b []byte, v uint64) []byte {
	var buf [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(buf[:], v)
	return append(b, buf[:n]...)
}

func appendTag(b []byte, field uint32, wireType uint8) []byte {
	return appendVarint(b, uint64(field<<3|uint32(wireType)))
}

func appendStringField(b []byte, field uint32, s string) []byte {
	b = appendTag(b, field, 2)
	b = appendVarint(b, uint64(len(s)))
	return append(b, s...)
}

func appendUint64Field(b []byte, field uint32, v uint64) []byte {
	b = appendTag(b, field, 0)
	return appendVarint(b, v)
}

func appendBoolField(b []byte, field uint32, v bool) []byte {
	b = appendTag(b, field, 0)
	if v {
		return append(b, 1)
	}
	return append(b, 0)
}

func consumeField(b []byte) (field uint32, wireType uint8, valVarint uint64, valBytes []byte, rest []byte, err error) {
	tag, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, 0, nil, nil, fmt.Errorf("invalid protobuf tag")
	}
	b = b[n:]
	field = uint32(tag >> 3)
	wireType = uint8(tag & 7)
	switch wireType {
	case 0: // varint
		v, m := binary.Uvarint(b)
		if m <= 0 {
			return 0, 0, 0, nil, nil, fmt.Errorf("invalid varint for field %d", field)
		}
		return field, wireType, v, nil, b[m:], nil
	case 1: // 64-bit
		if len(b) < 8 {
			return 0, 0, 0, nil, nil, fmt.Errorf("truncated 64-bit field %d", field)
		}
		return field, wireType, binary.LittleEndian.Uint64(b[:8]), b[:8], b[8:], nil
	case 2: // length-delimited
		l, m := binary.Uvarint(b)
		if m <= 0 || uint64(len(b)-m) < l {
			return 0, 0, 0, nil, nil, fmt.Errorf("truncated bytes field %d", field)
		}
		start := m
		end := m + int(l)
		return field, wireType, l, b[start:end], b[end:], nil
	case 5: // 32-bit
		if len(b) < 4 {
			return 0, 0, 0, nil, nil, fmt.Errorf("truncated 32-bit field %d", field)
		}
		return field, wireType, uint64(binary.LittleEndian.Uint32(b[:4])), b[:4], b[4:], nil
	default:
		return 0, 0, 0, nil, nil, fmt.Errorf("unsupported wire type %d for field %d", wireType, field)
	}
}

type VirtaxNetwork struct {
	ID   string
	Name string
}

func decodeNetwork(b []byte) (VirtaxNetwork, error) {
	var net VirtaxNetwork
	for len(b) > 0 {
		f, wt, _, vb, rest, err := consumeField(b)
		if err != nil {
			return net, err
		}
		b = rest
		if wt == 2 {
			switch f {
			case 1:
				net.ID = string(vb)
			case 2:
				net.Name = string(vb)
			}
		}
	}
	return net, nil
}

func decodeNetworkList(b []byte) ([]VirtaxNetwork, error) {
	var out []VirtaxNetwork
	for len(b) > 0 {
		f, wt, _, vb, rest, err := consumeField(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if f == 1 && wt == 2 {
			n, err := decodeNetwork(vb)
			if err != nil {
				return nil, err
			}
			out = append(out, n)
		}
	}
	return out, nil
}

type VirtaxNetDevice struct {
	Name    string
	Network string
	Address string
	Names   []string
}

type VirtaxPlaced struct {
	ID    string
	Name  string
	Phase uint64
	Nets  []VirtaxNetDevice
}

func decodeNetDevice(b []byte) (VirtaxNetDevice, error) {
	var nd VirtaxNetDevice
	for len(b) > 0 {
		f, wt, _, vb, rest, err := consumeField(b)
		if err != nil {
			return nd, err
		}
		b = rest
		if wt == 2 {
			switch f {
			case 1:
				nd.Name = string(vb)
			case 2:
				nd.Network = string(vb)
			case 3:
				nd.Address = string(vb)
			case 5:
				nd.Names = append(nd.Names, string(vb))
			}
		}
	}
	return nd, nil
}

func decodeDevice(b []byte) (*VirtaxNetDevice, error) {
	for len(b) > 0 {
		f, wt, _, vb, rest, err := consumeField(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if f == 2 && wt == 2 {
			nd, err := decodeNetDevice(vb)
			if err != nil {
				return nil, err
			}
			return &nd, nil
		}
	}
	return nil, nil
}

func decodeShapeNets(b []byte) ([]VirtaxNetDevice, error) {
	var nets []VirtaxNetDevice
	for len(b) > 0 {
		f, wt, _, vb, rest, err := consumeField(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if f == 5 && wt == 2 {
			nd, err := decodeDevice(vb)
			if err != nil {
				return nil, err
			}
			if nd != nil {
				nets = append(nets, *nd)
			}
		}
	}
	return nets, nil
}

func decodePlaced(b []byte) (VirtaxPlaced, error) {
	var p VirtaxPlaced
	for len(b) > 0 {
		f, wt, vv, vb, rest, err := consumeField(b)
		if err != nil {
			return p, err
		}
		b = rest
		switch {
		case f == 1 && wt == 2:
			p.ID = string(vb)
		case f == 2 && wt == 2:
			nets, err := decodeShapeNets(vb)
			if err != nil {
				return p, err
			}
			p.Nets = nets
		case f == 8 && wt == 0:
			p.Phase = vv
		case f == 10 && wt == 2:
			p.Name = string(vb)
		}
	}
	return p, nil
}

func decodeMachineList(b []byte) ([]VirtaxPlaced, error) {
	var out []VirtaxPlaced
	for len(b) > 0 {
		f, wt, _, vb, rest, err := consumeField(b)
		if err != nil {
			return nil, err
		}
		b = rest
		if f == 1 && wt == 2 {
			p, err := decodePlaced(vb)
			if err != nil {
				return nil, err
			}
			out = append(out, p)
		}
	}
	return out, nil
}

type VirtaxEvent struct {
	At      uint64
	Kind    string // "created", "removed", "phase", "moved", "changed", "other"
	Machine string
}

func decodeFirstString(b []byte) (string, error) {
	for len(b) > 0 {
		f, wt, _, vb, rest, err := consumeField(b)
		if err != nil {
			return "", err
		}
		b = rest
		if f == 1 && wt == 2 {
			return string(vb), nil
		}
	}
	return "", nil
}

func decodeEvent(b []byte) (VirtaxEvent, error) {
	ev := VirtaxEvent{Kind: "other"}
	for len(b) > 0 {
		f, wt, vv, vb, rest, err := consumeField(b)
		if err != nil {
			return ev, err
		}
		b = rest
		switch {
		case f == 1 && wt == 0:
			ev.At = vv
		case f == 3 && wt == 2:
			ev.Kind = "created"
			ev.Machine, _ = decodeFirstString(vb)
		case f == 4 && wt == 2:
			ev.Kind = "removed"
			ev.Machine, _ = decodeFirstString(vb)
		case f == 5 && wt == 2:
			ev.Kind = "phase"
			ev.Machine, _ = decodeFirstString(vb)
		case f == 6 && wt == 2:
			ev.Kind = "moved"
			ev.Machine, _ = decodeFirstString(vb)
		case f == 21 && wt == 2:
			ev.Kind = "changed"
		}
	}
	return ev, nil
}
