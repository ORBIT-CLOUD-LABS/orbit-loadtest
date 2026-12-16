package vaultsign

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// AppRole은 사람 로그인 없이 서명하는 Vault AppRole이다. io 실행 서버만 쓴다.
// 역할의 정책은 서명과 공개 키 조회만 허용한다(orbit-infrastructure firmware-sign 정책).
type AppRole struct {
	RoleID string
	// SecretIDFile은 secret id가 든 파일이다. 로그인할 때마다 읽고, 값은 Client에 남기지 않는다.
	SecretIDFile string
}

// renewBefore는 AppRole 토큰이 끝나기 이만큼 전에 새로 로그인하는 시간이다. 사람 로그인의 1분 기준과 같다.
const renewBefore = time.Minute

// appRoleLogin은 살아 있는 토큰이 있으면 그것을 쓰고, 없거나 곧 끝나면 AppRole로 새로 받는다.
// 받은 토큰은 메모리에만 두고 파일(TokenFile)에 쓰지 않는다.
func (c *Client) appRoleLogin(ctx context.Context) (string, error) {
	now := time.Now
	if c.now != nil {
		now = c.now
	}
	if c.token != "" && now().Add(renewBefore).Before(c.expires) {
		return c.token, nil
	}
	c.token, c.expires = "", time.Time{}
	if c.AppRole.RoleID == "" || c.AppRole.SecretIDFile == "" {
		return "", errors.New("Vault AppRole의 role id와 secret id 파일이 필요하다")
	}
	b, err := os.ReadFile(c.AppRole.SecretIDFile)
	if err != nil {
		return "", fmt.Errorf("Vault AppRole secret id 파일 %s를 읽지 못했다: %w", c.AppRole.SecretIDFile, err)
	}
	secret := strings.TrimSpace(string(b))
	if secret == "" {
		return "", fmt.Errorf("Vault AppRole secret id 파일 %s가 비어 있다", c.AppRole.SecretIDFile)
	}
	var r struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int    `json:"lease_duration"`
		} `json:"auth"`
	}
	body := map[string]string{"role_id": c.AppRole.RoleID, "secret_id": secret}
	if err := c.call(ctx, http.MethodPost, "auth/approle/login", "", body, &r); err != nil {
		return "", fmt.Errorf("Vault AppRole 로그인 실패(secret id 만료·교체, 로그인 허용 주소 확인): %w", err)
	}
	if r.Auth.ClientToken == "" || r.Auth.LeaseDuration <= 0 {
		return "", errors.New("Vault AppRole 로그인 응답에 토큰이나 수명이 없다")
	}
	c.token = r.Auth.ClientToken
	c.expires = now().Add(time.Duration(r.Auth.LeaseDuration) * time.Second)
	return c.token, nil
}
