package redact

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/netip"
	"sync"
)

//go:generate go run gen_hosts.go

// hostsJSON은 주소 → VM·호스트 이름 대응표다. orbit-infrastructure 인벤토리에서 gen_hosts.go로 만든다.
// 인벤토리의 주소가 바뀌면 go generate로 다시 만든다.
//
//go:embed hosts.json
var hostsJSON []byte

// Hosts는 내장 대응표(hosts.json)를 읽는다.
func Hosts() (map[netip.Addr]string, error) {
	var raw map[string]string
	if err := json.Unmarshal(hostsJSON, &raw); err != nil {
		return nil, fmt.Errorf("hosts.json: %w", err)
	}
	out := make(map[netip.Addr]string, len(raw))
	for s, name := range raw {
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("hosts.json: %w", err)
		}
		out[addr] = name
	}
	return out, nil
}

// Default는 내장 대응표로 만든 필터다. 대응표는 테스트가 확인하므로 읽기 실패는 빌드 잘못이다.
var Default = sync.OnceValue(func() *Filter {
	hosts, err := Hosts()
	if err != nil {
		panic(err)
	}
	return New(hosts)
})
