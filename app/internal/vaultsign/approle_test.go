package vaultsign

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeAppRoleVault는 AppRole 로그인과 Transit 서명만 흉내 낸다. 로그인마다 새 토큰을 준다.
func fakeAppRoleVault(t *testing.T, priv ed25519.PrivateKey) (*Client, *[]string) {
	var logins []string // 로그인마다 받은 secret id
	valid := map[string]bool{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/auth/approle/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			RoleID   string `json:"role_id"`
			SecretID string `json:"secret_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.RoleID != "role" || in.SecretID != "s3cret" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"errors":["invalid role or secret ID"]}`))
			return
		}
		logins = append(logins, in.SecretID)
		tok := "tok" + string(rune('0'+len(logins)))
		valid[tok] = true
		_, _ = w.Write([]byte(`{"auth":{"client_token":"` + tok + `","lease_duration":300}}`))
	})
	mux.HandleFunc("POST /v1/transit/sign/firmware-signing", func(w http.ResponseWriter, r *http.Request) {
		if !valid[r.Header.Get("X-Vault-Token")] {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
			return
		}
		var in struct{ Input string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		msg, _ := base64.StdEncoding.DecodeString(in.Input)
		_, _ = w.Write([]byte(`{"data":{"signature":"vault:v1:` + base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg)) + `"}}`))
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "vault-ca.crt")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600))
	secret := filepath.Join(dir, "secret-id")
	require.NoError(t, os.WriteFile(secret, []byte("s3cret\n"), 0o600))
	c := &Client{
		Addr: srv.URL, CACert: ca, TokenFile: filepath.Join(dir, "vault-token"),
		PAT: func() (string, error) {
			t.Fatal("AppRole이면 사람 로그인(PAT)을 쓰지 않는다")
			return "", nil
		},
		AppRole: &AppRole{RoleID: "role", SecretIDFile: secret},
	}
	return c, &logins
}

func TestAppRoleSignWithoutPersonLogin(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	c, logins := fakeAppRoleVault(t, priv)
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	c.now = func() time.Time { return now }

	payload := Payload("SONATA", "1.0.1", "aa", 1)
	sig, err := c.Sign(context.Background(), payload)
	require.NoError(t, err)
	assert.True(t, Verify(pub, payload, sig))
	_, err = c.Sign(context.Background(), payload)
	require.NoError(t, err)
	assert.Len(t, *logins, 1, "살아 있는 토큰은 다시 쓴다")
	_, err = os.Stat(c.TokenFile)
	assert.ErrorIs(t, err, os.ErrNotExist, "AppRole 토큰은 파일에 남기지 않는다")

	// 수명(300초)이 1분 안으로 남으면 다시 로그인한다.
	now = now.Add(241 * time.Second)
	_, err = c.Sign(context.Background(), payload)
	require.NoError(t, err)
	assert.Len(t, *logins, 2)
}

func TestAppRoleLoginErrorHidesSecret(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	c, _ := fakeAppRoleVault(t, priv)
	c.AppRole.RoleID = "other"
	_, err := c.Sign(context.Background(), []byte("x"))
	require.ErrorContains(t, err, "AppRole 로그인 실패")
	assert.NotContains(t, err.Error(), "s3cret")
}

func TestAppRoleSecretFileMissingOrEmpty(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	c, _ := fakeAppRoleVault(t, priv)
	require.NoError(t, os.WriteFile(c.AppRole.SecretIDFile, []byte("\n"), 0o600))
	_, err := c.Sign(context.Background(), []byte("x"))
	assert.ErrorContains(t, err, "비어 있다")

	c.AppRole.SecretIDFile = filepath.Join(t.TempDir(), "none")
	_, err = c.Sign(context.Background(), []byte("x"))
	assert.ErrorContains(t, err, "secret id 파일")
}
