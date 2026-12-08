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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPayload(t *testing.T) {
	// 서버 FirmwareSignaturePayload와 같은 다섯 줄, 끝 줄바꿈 없음
	assert.Equal(t, "orbit-firmware-v1\nSONATA\n1.1.0\nabcd\n10485760", string(Payload("SONATA", "1.1.0", "ABCD", 10485760)))
}

func TestParseVault(t *testing.T) {
	s, err := ParseVault("vault:v2:QUJD")
	require.NoError(t, err)
	assert.Equal(t, Signature{KeyID: "v2", Value: "QUJD"}, s)
	for _, bad := range []string{"", "QUJD", "vault:1:QUJD", "vault:vx:QUJD", "vault:v1:", "x:v1:QUJD"} {
		_, err := ParseVault(bad)
		assert.Error(t, err, bad)
	}
}

// fakeVault는 Transit 서명·키 조회와 토큰 확인·GitHub 로그인만 흉내 낸다.
func fakeVault(t *testing.T, priv ed25519.PrivateKey, validToken string) (*httptest.Server, *Client, *int) {
	logins := 0
	mux := http.NewServeMux()
	auth := func(w http.ResponseWriter, r *http.Request) bool {
		if r.Header.Get("X-Vault-Token") != validToken {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
			return false
		}
		return true
	}
	mux.HandleFunc("GET /v1/auth/token/lookup-self", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			_, _ = w.Write([]byte(`{"data":{"ttl":3600}}`))
		}
	})
	mux.HandleFunc("POST /v1/auth/github/login", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ Token string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.Token != "pat" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		logins++
		_, _ = w.Write([]byte(`{"auth":{"client_token":"` + validToken + `"}}`))
	})
	mux.HandleFunc("POST /v1/transit/sign/firmware-signing", func(w http.ResponseWriter, r *http.Request) {
		if !auth(w, r) {
			return
		}
		var in struct{ Input string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		msg, _ := base64.StdEncoding.DecodeString(in.Input)
		sig := base64.StdEncoding.EncodeToString(ed25519.Sign(priv, msg))
		_, _ = w.Write([]byte(`{"data":{"signature":"vault:v1:` + sig + `","key_version":1}}`))
	})
	mux.HandleFunc("GET /v1/transit/keys/firmware-signing", func(w http.ResponseWriter, r *http.Request) {
		if auth(w, r) {
			pub := base64.StdEncoding.EncodeToString(priv.Public().(ed25519.PublicKey))
			_, _ = w.Write([]byte(`{"data":{"keys":{"1":{"public_key":"` + pub + `"}}}}`))
		}
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	ca := filepath.Join(dir, "vault-ca.crt")
	require.NoError(t, os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600))
	c := &Client{Addr: srv.URL, CACert: ca, TokenFile: filepath.Join(dir, "vault-token"), PAT: func() (string, error) { return "pat", nil }}
	return srv, c, &logins
}

func TestSignWithPATLogin(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	_, c, logins := fakeVault(t, priv, "tok")
	require.NoError(t, os.WriteFile(c.TokenFile, []byte("expired\n"), 0o600))

	payload := Payload("SONATA", "1.1.0", "aa", 1)
	sig, err := c.Sign(context.Background(), payload)
	require.NoError(t, err)
	assert.Equal(t, "v1", sig.KeyID)
	assert.Regexp(t, `^[A-Za-z0-9+/]{86}==$`, sig.Value) // 서버가 받는 형식
	assert.True(t, Verify(pub, payload, sig))
	assert.False(t, Verify(pub, Payload("SONATA", "1.1", "aa", 1), sig))
	assert.Equal(t, 1, *logins)
	saved, _ := os.ReadFile(c.TokenFile)
	assert.Equal(t, "tok\n", string(saved)) // 새 토큰은 orbit-ssh-refresh.sh와 같은 파일에

	keys, err := c.PublicKeys(context.Background())
	require.NoError(t, err)
	assert.Equal(t, pub, keys["v1"])
}

func TestSignWithSavedToken(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, c, logins := fakeVault(t, priv, "tok")
	require.NoError(t, os.WriteFile(c.TokenFile, []byte("tok\n"), 0o600))
	c.PAT = nil
	_, err := c.Sign(context.Background(), []byte("x"))
	require.NoError(t, err)
	assert.Equal(t, 0, *logins)
}

func TestSignNoCredentials(t *testing.T) {
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	_, c, _ := fakeVault(t, priv, "tok")
	c.PAT = func() (string, error) { return "", nil }
	_, err := c.Sign(context.Background(), []byte("x"))
	assert.ErrorContains(t, err, "orbit-ssh-setup.sh")
}

func TestMissingCA(t *testing.T) {
	c := &Client{Addr: "https://127.0.0.1:1", CACert: filepath.Join(t.TempDir(), "none.crt")}
	_, err := c.Sign(context.Background(), []byte("x"))
	assert.ErrorContains(t, err, "Vault CA")
}
