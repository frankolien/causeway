package main

import (
	"bytes"
	"fmt"
	"log"
	"os/exec"
	"strings"
)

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
