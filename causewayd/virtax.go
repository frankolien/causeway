package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"

	"golang.org/x/net/http2"
)

type VirtaxClient struct {
	baseURL string
	apiKey  string
	httpc   *http.Client
}

func NewVirtaxClient(addr, apiKey string) *VirtaxClient {
	if !strings.Contains(addr, ":") {
		addr = addr + ":7400"
	}
	tr := &http2.Transport{
		AllowHTTP: true,
		DialTLSContext: func(ctx context.Context, network, a string, _ *tls.Config) (net.Conn, error) {
			var d net.Dialer
			d.Timeout = 10 * time.Second
			d.KeepAlive = 30 * time.Second
			return d.DialContext(ctx, network, a)
		},
		ReadIdleTimeout: 30 * time.Second,
		PingTimeout:     10 * time.Second,
	}
	return &VirtaxClient{
		baseURL: "http://" + addr,
		apiKey:  strings.TrimSpace(apiKey),
		httpc:   &http.Client{Transport: tr},
	}
}

func frameGRPC(payload []byte) []byte {
	out := make([]byte, 5+len(payload))
	out[0] = 0 // uncompressed
	binary.BigEndian.PutUint32(out[1:5], uint32(len(payload)))
	copy(out[5:], payload)
	return out
}

func readGRPCFrame(r io.Reader) ([]byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[0] != 0 {
		return nil, fmt.Errorf("compressed gRPC frames not supported (flag=%d)", hdr[0])
	}
	n := binary.BigEndian.Uint32(hdr[1:5])
	if n > 16*1024*1024 {
		return nil, fmt.Errorf("gRPC frame too large: %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (c *VirtaxClient) unary(ctx context.Context, method string, reqPayload []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+method, bytes.NewReader(frameGRPC(reqPayload)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("grpc %s http status %d", method, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	grpcStatus := resp.Trailer.Get("Grpc-Status")
	if grpcStatus == "" {
		grpcStatus = resp.Header.Get("Grpc-Status")
	}
	if grpcStatus != "" && grpcStatus != "0" {
		msg := resp.Trailer.Get("Grpc-Message")
		if msg == "" {
			msg = resp.Header.Get("Grpc-Message")
		}
		return nil, fmt.Errorf("grpc %s status=%s msg=%s", method, grpcStatus, msg)
	}
	if len(body) < 5 {
		return nil, nil
	}
	return readGRPCFrame(bytes.NewReader(body))
}

func (c *VirtaxClient) ListNetworks(ctx context.Context) ([]VirtaxNetwork, error) {
	resp, err := c.unary(ctx, "/virtax.control.network.Network/List", nil)
	if err != nil {
		return nil, err
	}
	return decodeNetworkList(resp)
}

func (c *VirtaxClient) ListMachines(ctx context.Context, networkID string) ([]VirtaxPlaced, error) {
	var req []byte
	if networkID != "" {
		req = appendStringField(req, 4, networkID)
	}
	resp, err := c.unary(ctx, "/virtax.control.machine.Machine/List", req)
	if err != nil {
		return nil, err
	}
	return decodeMachineList(resp)
}

func (c *VirtaxClient) GetMachine(ctx context.Context, machineID string) (VirtaxPlaced, error) {
	req := appendStringField(nil, 1, machineID)
	resp, err := c.unary(ctx, "/virtax.control.machine.Machine/Get", req)
	if err != nil {
		return VirtaxPlaced{}, err
	}
	return decodePlaced(resp)
}

func (c *VirtaxClient) WatchEvents(ctx context.Context, after uint64, hasAfter bool, onEvent func(VirtaxEvent)) error {
	var reqPayload []byte
	if hasAfter {
		reqPayload = appendUint64Field(reqPayload, 1, after)
	}
	reqPayload = appendBoolField(reqPayload, 2, true) // follow = true

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/virtax.control.cluster.Cluster/Events", bytes.NewReader(frameGRPC(reqPayload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("events http status %d", resp.StatusCode)
	}
	if gs := resp.Header.Get("Grpc-Status"); gs != "" && gs != "0" {
		return fmt.Errorf("events immediate grpc status=%s msg=%s", gs, resp.Header.Get("Grpc-Message"))
	}

	for {
		frame, err := readGRPCFrame(resp.Body)
		if err != nil {
			if err == io.EOF {
				gs := resp.Trailer.Get("Grpc-Status")
				if gs != "" && gs != "0" {
					return fmt.Errorf("events stream ended grpc status=%s msg=%s", gs, resp.Trailer.Get("Grpc-Message"))
				}
				return io.EOF
			}
			return err
		}
		ev, err := decodeEvent(frame)
		if err != nil {
			return fmt.Errorf("decode event: %w", err)
		}
		onEvent(ev)
	}
}
