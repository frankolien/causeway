package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os/exec"
	"strings"
)

type NftCounters struct {
	BlockedOutPackets uint64 `json:"blocked_out_packets"`
	BlockedOutBytes   uint64 `json:"blocked_out_bytes"`
	BlockedInPackets  uint64 `json:"blocked_in_packets"`
	BlockedInBytes    uint64 `json:"blocked_in_bytes"`
}

func syncNftSet(setName string, ips []string) {
	var script strings.Builder
	script.WriteString(fmt.Sprintf("flush set inet causeway %s\n", setName))
	if len(ips) > 0 {
		script.WriteString(fmt.Sprintf("add element inet causeway %s { %s }\n", setName, strings.Join(ips, ", ")))
	}
	cmd := exec.Command("nft", "-f", "-")
	cmd.Stdin = strings.NewReader(script.String())
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		log.Printf("nft sync %s (%v) error: %v (%s)", setName, ips, err, strings.TrimSpace(stderr.String()))
		return
	}
	log.Printf("nft set %s updated: %v", setName, ips)
}

func ReadNftCounters() NftCounters {
	var out NftCounters
	raw, err := exec.Command("nft", "-j", "list", "counters", "table", "inet", "causeway").Output()
	if err != nil {
		return out
	}
	var doc struct {
		Nftables []struct {
			Counter *struct {
				Name    string `json:"name"`
				Packets uint64 `json:"packets"`
				Bytes   uint64 `json:"bytes"`
			} `json:"counter"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return out
	}
	for _, item := range doc.Nftables {
		if item.Counter == nil {
			continue
		}
		switch item.Counter.Name {
		case "blocked_out":
			out.BlockedOutPackets = item.Counter.Packets
			out.BlockedOutBytes = item.Counter.Bytes
		case "blocked_in":
			out.BlockedInPackets = item.Counter.Packets
			out.BlockedInBytes = item.Counter.Bytes
		}
	}
	return out
}
