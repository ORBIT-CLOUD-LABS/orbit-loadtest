//go:build ignore

// gen_hosts는 orbit-infrastructure 인벤토리(ansible/inventory/hosts.yml)에서 주소 → 이름 대응표
// hosts.json을 만든다. 호스트 변수 가운데 주소 키(addrKeys)만 읽고, MAC·자원·접속 방식 같은
// 다른 값은 가져오지 않는다.
//
//	go generate ./internal/redact            # 저장소 옆에 orbit-infrastructure가 있을 때
//	go run gen_hosts.go -inventory <hosts.yml> # 다른 곳에 있을 때 (internal/redact 폴더에서)
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/netip"
	"os"

	"go.yaml.in/yaml/v3"
)

// addrKeys는 주소로 읽는 호스트 변수다. 값은 주소 하나 또는 주소 목록이다.
var addrKeys = []string{"ansible_host", "lan_ip", "wifi_ip", "outer_ip", "tailscale_ip", "zone_ips"}

func main() {
	inventory := flag.String("inventory", "../../../../orbit-infrastructure/ansible/inventory/hosts.yml", "orbit-infrastructure 인벤토리 파일")
	out := flag.String("out", "hosts.json", "만들 대응표 파일")
	flag.Parse()

	b, err := os.ReadFile(*inventory)
	if err != nil {
		log.Fatalf("인벤토리를 읽지 못했습니다(-inventory로 경로를 줍니다): %v", err)
	}
	var root map[string]any
	if err := yaml.Unmarshal(b, &root); err != nil {
		log.Fatalf("%s: %v", *inventory, err)
	}
	names := map[string]string{}
	if err := walkGroup(root["all"], names); err != nil {
		log.Fatalf("%s: %v", *inventory, err)
	}
	if len(names) == 0 {
		log.Fatalf("%s: 주소를 하나도 찾지 못했습니다", *inventory)
	}
	data, err := json.MarshalIndent(names, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s: 주소 %d개\n", *out, len(names))
}

// walkGroup은 Ansible 인벤토리 그룹(hosts, children)을 따라 내려가며 호스트 주소를 모은다.
func walkGroup(node any, names map[string]string) error {
	group, _ := node.(map[string]any)
	hosts, _ := group["hosts"].(map[string]any)
	for host, vars := range hosts {
		if err := addHost(host, vars, names); err != nil {
			return err
		}
	}
	children, _ := group["children"].(map[string]any)
	for _, child := range children {
		if err := walkGroup(child, names); err != nil {
			return err
		}
	}
	return nil
}

func addHost(host string, vars any, names map[string]string) error {
	m, _ := vars.(map[string]any)
	for _, key := range addrKeys {
		var values []any
		switch v := m[key].(type) {
		case string:
			values = []any{v}
		case []any:
			values = v
		}
		for _, v := range values {
			s, _ := v.(string)
			addr, err := netip.ParseAddr(s)
			if err != nil {
				continue // Jinja 식처럼 주소가 아닌 값은 건너뛴다
			}
			if prev, ok := names[addr.String()]; ok && prev != host {
				return fmt.Errorf("주소 %s가 %s와 %s에 함께 있습니다", addr, prev, host)
			}
			names[addr.String()] = host
		}
	}
	return nil
}
