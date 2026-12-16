// Package vaultsign은 Vault Transit 키(transit/firmware-signing, ed25519)로 펌웨어
// 서명을 만든다. 서명 대상과 형식은 서버(FirmwareSignaturePayload)와 같다.
//
// 로그인은 orbit-infrastructure의 scripts/orbit-ssh-refresh.sh와 같은 길을 쓴다.
// ~/.orbit/vault-token이 살아 있으면 그걸 쓰고, 아니면 키체인의 GitHub PAT
// (orbit-github-pat)로 GitHub 로그인한 뒤 새 토큰을 같은 파일에 둔다. 그래서
// orbit-ssh-setup.sh를 한 번 돌린 Mac이면 따로 설정할 것이 없다.
//
// 사람이 없는 io 실행 서버는 Client.AppRole로 서명 전용 AppRole에 로그인한다(approle.go).
package vaultsign

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// Mount와 Key는 orbit-infrastructure roles/vault 기본값(hvault_transit_mount, hvault_firmware_key)이다.
	Mount = "transit"
	Key   = "firmware-signing"
	// PayloadFormat은 서명 대상 첫 줄이다. 서버와 차량이 같은 값을 쓴다.
	PayloadFormat = "orbit-firmware-v1"
	// DefaultAddr는 Vault VM 주소다.
	DefaultAddr = "https://vault.orbit-labs.space:8200"
)

// Payload는 서명 대상이다. 다섯 줄을 \n으로 잇고 끝에 줄바꿈을 붙이지 않는다.
// 버전은 등록할 표기 그대로 넣는다(1.0과 1.0.0은 다른 서명).
func Payload(model, version, sha256Hex string, size int64) []byte {
	return []byte(strings.Join([]string{PayloadFormat, model, version, strings.ToLower(sha256Hex), strconv.FormatInt(size, 10)}, "\n"))
}

// Signature는 캠페인 대시보드 등록 칸에 넣는 값이다.
type Signature struct {
	KeyID string `json:"keyId"` // v1
	Value string `json:"value"` // base64 (vault:v1: 뒤)
}

// ParseVault는 vault:v<버전>:<base64>를 나눈다.
func ParseVault(s string) (Signature, error) {
	parts := strings.SplitN(strings.TrimSpace(s), ":", 3)
	if len(parts) != 3 || parts[0] != "vault" || !strings.HasPrefix(parts[1], "v") || parts[2] == "" {
		return Signature{}, fmt.Errorf("Vault 서명 형식이 아니다(vault:v1:<base64>)")
	}
	if _, err := strconv.Atoi(parts[1][1:]); err != nil {
		return Signature{}, fmt.Errorf("Vault 서명 키 버전 %q", parts[1])
	}
	return Signature{KeyID: parts[1], Value: parts[2]}, nil
}

// Verify는 공개 키로 서명을 확인한다.
func Verify(pub ed25519.PublicKey, payload []byte, sig Signature) bool {
	raw, err := base64.StdEncoding.DecodeString(sig.Value)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	return ed25519.Verify(pub, payload, raw)
}

// Client는 Vault에 서명을 요청한다.
type Client struct {
	Addr      string
	CACert    string                 // 내부 CA 파일 (~/.orbit/vault-ca.crt)
	TokenFile string                 // ~/.orbit/vault-token
	PAT       func() (string, error) // GitHub PAT. 없으면 빈 문자열
	// AppRole이 있으면 사람 로그인(TokenFile·PAT) 대신 AppRole로 로그인한다(approle.go).
	AppRole *AppRole

	http  *http.Client
	token string
	// expires는 AppRole 토큰이 끝나는 때다. 사람 로그인 토큰은 0으로 두고 다시 확인하지 않는다.
	expires time.Time
	now     func() time.Time
}

// OrbitDir는 orbit-ssh-setup.sh가 쓰는 폴더(~/.orbit)다.
func OrbitDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".orbit")
}

// DefaultCACert는 orbit-ssh-setup.sh가 두는 Vault CA 위치다.
func DefaultCACert() string { return filepath.Join(OrbitDir(), "vault-ca.crt") }

func (c *Client) client() (*http.Client, error) {
	if c.http != nil {
		return c.http, nil
	}
	pem, err := os.ReadFile(c.CACert)
	if err != nil {
		return nil, fmt.Errorf("Vault CA %s를 읽지 못했다. orbit-infrastructure의 scripts/orbit-ssh-setup.sh를 먼저 실행한다: %w", c.CACert, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("Vault CA %s가 PEM 인증서가 아니다", c.CACert)
	}
	c.http = &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{
		Proxy:           http.ProxyFromEnvironment,
		TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
	}}
	return c.http, nil
}

type apiError struct {
	Status int
	Errors []string
}

func (e *apiError) Error() string {
	if len(e.Errors) > 0 {
		return fmt.Sprintf("Vault HTTP %d: %s", e.Status, strings.Join(e.Errors, "; "))
	}
	return fmt.Sprintf("Vault HTTP %d", e.Status)
}

func (c *Client) call(ctx context.Context, method, path, token string, body, out any) error {
	hc, err := c.client()
	if err != nil {
		return err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.Addr, "/")+"/v1/"+path, rd)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Vault-Token", token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("Vault %s에 연결하지 못했다(Tailscale 연결 확인): %w", c.Addr, err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		e := &apiError{Status: resp.StatusCode}
		_ = json.Unmarshal(data, e)
		var v struct{ Errors []string }
		if json.Unmarshal(data, &v) == nil {
			e.Errors = v.Errors
		}
		return e
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

// login은 저장된 토큰을 확인하고, 없거나 1분 안에 끝나면 GitHub PAT로 새로 받는다.
// AppRole이 있으면 그쪽으로 로그인한다.
func (c *Client) login(ctx context.Context) (string, error) {
	if c.AppRole != nil {
		return c.appRoleLogin(ctx)
	}
	if c.token != "" {
		return c.token, nil
	}
	if _, err := c.client(); err != nil {
		return "", err
	}
	if b, err := os.ReadFile(c.TokenFile); err == nil {
		tok := strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
		var r struct {
			Data struct {
				TTL int `json:"ttl"`
			} `json:"data"`
		}
		if tok != "" {
			err := c.call(ctx, http.MethodGet, "auth/token/lookup-self", tok, nil, &r)
			var ae *apiError
			switch {
			case err == nil && time.Duration(r.Data.TTL)*time.Second > renewBefore:
				c.token = tok
				return tok, nil
			case err != nil && !errors.As(err, &ae):
				return "", err // 연결 실패는 PAT로도 안 된다
			}
		}
	}
	pat := ""
	if c.PAT != nil {
		p, err := c.PAT()
		if err != nil {
			return "", err
		}
		pat = p
	}
	if pat == "" {
		return "", fmt.Errorf("Vault 토큰(%s)이 없거나 만료됐고 키체인에 GitHub PAT(orbit-github-pat)도 없다. orbit-infrastructure의 scripts/orbit-ssh-setup.sh를 실행한다", c.TokenFile)
	}
	var r struct {
		Auth struct {
			ClientToken string `json:"client_token"`
		} `json:"auth"`
	}
	if err := c.call(ctx, http.MethodPost, "auth/github/login", "", map[string]string{"token": pat}, &r); err != nil {
		return "", fmt.Errorf("Vault GitHub 로그인 실패(PAT 만료나 read:org 권한 확인, PAT 교체는 orbit-ssh-setup.sh --reset-pat): %w", err)
	}
	if r.Auth.ClientToken == "" {
		return "", fmt.Errorf("Vault 로그인 응답에 토큰이 없다")
	}
	c.token = r.Auth.ClientToken
	if err := os.MkdirAll(filepath.Dir(c.TokenFile), 0o700); err == nil {
		_ = os.WriteFile(c.TokenFile, []byte(c.token+"\n"), 0o600)
	}
	return c.token, nil
}

// Sign은 payload에 서명한다.
func (c *Client) Sign(ctx context.Context, payload []byte) (Signature, error) {
	tok, err := c.login(ctx)
	if err != nil {
		return Signature{}, err
	}
	var r struct {
		Data struct {
			Signature string `json:"signature"`
		} `json:"data"`
	}
	in := map[string]string{"input": base64.StdEncoding.EncodeToString(payload)}
	if err := c.call(ctx, http.MethodPost, Mount+"/sign/"+Key, tok, in, &r); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == http.StatusForbidden {
			if c.AppRole != nil {
				return Signature{}, fmt.Errorf("펌웨어 서명 권한이 없다(AppRole의 firmware-sign 정책, 로그인 허용 주소 확인): %w", err)
			}
			return Signature{}, fmt.Errorf("펌웨어 서명 권한이 없다(GitHub orbit 팀의 firmware-sign 정책): %w", err)
		}
		return Signature{}, err
	}
	return ParseVault(r.Data.Signature)
}

// PublicKeys는 키 버전(v1 …)별 공개 키다.
func (c *Client) PublicKeys(ctx context.Context) (map[string]ed25519.PublicKey, error) {
	tok, err := c.login(ctx)
	if err != nil {
		return nil, err
	}
	var r struct {
		Data struct {
			Keys map[string]struct {
				PublicKey string `json:"public_key"`
			} `json:"keys"`
		} `json:"data"`
	}
	if err := c.call(ctx, http.MethodGet, Mount+"/keys/"+Key, tok, nil, &r); err != nil {
		return nil, err
	}
	out := map[string]ed25519.PublicKey{}
	for v, k := range r.Data.Keys {
		raw, err := base64.StdEncoding.DecodeString(k.PublicKey)
		if err == nil && len(raw) == ed25519.PublicKeySize {
			out["v"+v] = ed25519.PublicKey(raw)
		}
	}
	return out, nil
}
