package redact

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostsTableHasInventoryNames(t *testing.T) {
	hosts, err := Hosts()
	require.NoError(t, err)
	assert.Equal(t, "rp-ota-1", hosts[netip.MustParseAddr("10.10.20.3")])
	assert.Equal(t, "ota-main-2", hosts[netip.MustParseAddr("10.10.41.2")])
	assert.Equal(t, "fw-1", hosts[netip.MustParseAddr("10.10.51.252")], "구역별 fw 주소")
	assert.Equal(t, "astra", hosts[netip.MustParseAddr("192.168.200.200")], "와이파이 주소")
	assert.NotPanics(t, func() { Default() })
}

func TestStringRedactsEachRule(t *testing.T) {
	f := New(nil)
	cases := []struct {
		name, in, want string
	}{
		{"Authorization 헤더", "Authorization: Bearer eyJhbGciOi.abc.def", "Authorization: Bearer [REDACTED]"},
		{"Authorization Basic", "authorization: Basic dXNlcjpwYXNz", "authorization: Basic [REDACTED]"},
		{"Authorization JSON", `{"Authorization":"Bearer abc123"}`, `{"Authorization":"Bearer [REDACTED]"}`},
		{"Vault 서비스 토큰", "token hvs.CAESIJ2kq9lN0aBcDeFgHiJkLmNoPq used", "token hvs.[REDACTED] used"},
		{"Vault 배치 토큰", "X-Vault-Token: hvb.AAAAAQJ8Xb3kQ9zzzzzzzzzzzzzz", "X-Vault-Token: [REDACTED]"},
		{"OTA 관리자 토큰 env", "ADMIN_TOKEN=s3cr3t-admin-value", "ADMIN_TOKEN=[REDACTED]"},
		{"OTA 관리자 토큰 JSON", `{"adminToken": "s3cr3t-admin-value"}`, `{"adminToken": "[REDACTED]"}`},
		{"Vault 서명", "signature vault:v1:MEUCIQDx+abc/def==", "signature vault:v1:[REDACTED]"},
		{"서명 URL md5", "GET /firmware/A/1.1.0/firmware.bin?md5=Xb3kQ9_-a&expires=1761649200 200", "GET /firmware/A/1.1.0/firmware.bin?md5=[REDACTED]&expires=1761649200 200"},
		{"서명 URL S3", "https://s3/x?X-Amz-Credential=AKIA%2F1&X-Amz-Signature=abcd1234", "https://s3/x?X-Amz-Credential=[REDACTED]&X-Amz-Signature=[REDACTED]"},
		{"password=", "jdbc user=orbit password=hunter22 ssl=true", "jdbc user=orbit password=[REDACTED] ssl=true"},
		{"secret=", "client_secret='abcd-efgh'", "client_secret='[REDACTED]'"},
		{"token= 쿼리", "/stream?token=abcdef&x=1", "/stream?token=[REDACTED]&x=1"},
		{"JSON password", `{"password":"p\"w"}`, `{"password":"[REDACTED]"}`},
		{"로그 줄 안 JSON password", `{"line":"{\"password\":\"hunter22\",\"user\":\"x\"}"}`, `{"line":"{\"password\":\"[REDACTED]\",\"user\":\"x\"}"}`},
		{"로그 줄 안 JSON Authorization", `"{\"Authorization\":\"Bearer abc123\"}"`, `"{\"Authorization\":\"Bearer [REDACTED]\"}"`},
		{"YAML password", "  db:\n    password: hunter22\n", "  db:\n    password: [REDACTED]\n"},
		{"YAML 중첩 키는 그대로", "secret:\n  name: x", "secret:\n  name: x"},
		{"env YAML", "    - name: DB_PASSWORD\n      value: hunter22\n", "    - name: DB_PASSWORD\n      value: [REDACTED]\n"},
		{"env JSON", "{\n  \"name\": \"ADMIN_TOKEN\",\n  \"value\": \"s3cr3t\"\n}", "{\n  \"name\": \"ADMIN_TOKEN\",\n  \"value\": \"[REDACTED]\"\n}"},
		{"비밀값 아닌 글", "update finished result=SUCCESS tokens=3", "update finished result=SUCCESS tokens=3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, f.String(tc.in))
		})
	}
}

func TestStringReplacesPrivateIPs(t *testing.T) {
	f := New(map[netip.Addr]string{
		netip.MustParseAddr("10.10.20.3"): "rp-ota-1",
		netip.MustParseAddr("10.10.41.2"): "ota-main-2",
	})
	cases := []struct {
		name, in, want string
	}{
		{"표에 있는 주소", "upstream 10.10.20.3:443 → 10.10.41.2", "upstream rp-ota-1:443 → ota-main-2"},
		{"표에 없는 사설 주소는 대역", "client 10.10.20.77 and 192.168.100.107:9090", "client 10.10.20.x and 192.168.100.x:9090"},
		{"Tailscale 주소는 대역", "from 100.94.1.2", "from 100.94.1.x"},
		{"공인 주소는 그대로", "dns 8.8.8.8", "dns 8.8.8.8"},
		{"버전 번호는 그대로", "agent 10.10.20.3.1 and v1.2.3", "agent 10.10.20.3.1 and v1.2.3"},
		{"범위 밖 숫자", "999.10.20.3", "999.10.20.3"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, f.String(tc.in))
		})
	}
}

func TestWithSecretsMasksLiteralValues(t *testing.T) {
	f := New(nil).WithSecrets("glsa_abcdef", "ab")
	assert.Equal(t, "echo [REDACTED] ab", f.String("echo glsa_abcdef ab"))
	assert.Equal(t, "echo glsa_abcdef", New(nil).String("echo glsa_abcdef"), "원래 필터는 그대로")
}
