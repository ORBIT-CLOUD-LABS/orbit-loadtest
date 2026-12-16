package runserver

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/vaultsign"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeVault는 ed25519 키로 서명하는 Vault 가짜다. wrongKey면 다른 키로 서명한다.
type fakeVault struct {
	priv, other ed25519.PrivateKey
	wrongKey    bool
	keyCalls    int
}

func newFakeVault(t *testing.T) *fakeVault {
	_, priv, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	_, other, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	return &fakeVault{priv: priv, other: other}
}

func (v *fakeVault) Sign(_ context.Context, payload []byte) (vaultsign.Signature, error) {
	k := v.priv
	if v.wrongKey {
		k = v.other
	}
	return vaultsign.Signature{KeyID: "v1", Value: base64.StdEncoding.EncodeToString(ed25519.Sign(k, payload))}, nil
}

func (v *fakeVault) PublicKeys(context.Context) (map[string]ed25519.PublicKey, error) {
	v.keyCalls++
	return map[string]ed25519.PublicKey{"v1": v.priv.Public().(ed25519.PublicKey)}, nil
}

func request(dir string) firmware.Request {
	return firmware.Request{Models: []string{"K6-A", "K6-B"}, Versions: []string{"1.0.0"}, SizeMB: 1, Dir: dir}
}

func TestGenerateFirmwareSignsAndVerifies(t *testing.T) {
	dir := t.TempDir()
	v := newFakeVault(t)
	files, err := GenerateFirmware(context.Background(), request(dir), v, nil)
	require.NoError(t, err)
	require.Len(t, files, 2)
	for _, f := range files {
		assert.Equal(t, "v1", f.KeyID)
		assert.NotEmpty(t, f.Signature)
	}
	assert.Equal(t, 1, v.keyCalls, "공개 키는 처음 한 번만 받는다")
	csv, err := firmware.ReadCSV(filepath.Join(dir, "firmware.csv"))
	require.NoError(t, err)
	assert.Equal(t, files[1].Signature, csv[1].Signature)
}

func TestGenerateFirmwareRejectsUnverifiedSignature(t *testing.T) {
	v := newFakeVault(t)
	v.wrongKey = true
	_, err := GenerateFirmware(context.Background(), request(t.TempDir()), v, nil)
	assert.ErrorContains(t, err, "공개 키로 확인되지 않는다")
}

func TestGenerateFirmwareWithoutSigner(t *testing.T) {
	r := request(t.TempDir())
	r.Sign = func(firmware.File) (string, string, error) { return "", "", errors.New("불리면 안 됨") }
	files, err := GenerateFirmware(context.Background(), r, nil, nil)
	require.NoError(t, err)
	assert.Empty(t, files[0].Signature)
}

// fakeArtifacts는 펌웨어 등록 API 가짜다.
type fakeArtifacts struct {
	have   []ota.Artifact
	regErr map[string]error
	posted []string
}

func (f *fakeArtifacts) Artifacts(_ context.Context, model string) ([]ota.Artifact, error) {
	var out []ota.Artifact
	for _, a := range f.have {
		if a.Model == model {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeArtifacts) RegisterArtifact(_ context.Context, a ota.NewArtifact) (int64, error) {
	f.posted = append(f.posted, a.Model+" "+a.Version)
	if err := f.regErr[a.Model+" "+a.Version]; err != nil {
		return 0, err
	}
	return int64(len(f.posted)), nil
}

func TestRegisterFirmware(t *testing.T) {
	signed := func(m, v string) firmware.File {
		return firmware.File{Name: m + "-" + v, Model: m, Version: v, KeyID: "v1", Signature: "s"}
	}
	files := []firmware.File{
		signed("K6-A", "1.0.0"),                               // 이미 있음
		signed("K6-A", "2.0.0"),                               // 폐기된 것만 있어 다시 올림
		{Name: "K6-A-3.0.0", Model: "K6-A", Version: "3.0.0"}, // 서명 없음
		signed("K6-B", "1.0.0"),                               // 서버 거절
		signed("K6-A", "2.0.0"),                               // 같은 회차에 방금 올림
	}
	c := &fakeArtifacts{
		have: []ota.Artifact{
			{Model: "K6-A", Version: "1.0.0", Status: "ACTIVE"},
			{Model: "K6-A", Version: "2.0.0", Status: "REVOKED"},
		},
		regErr: map[string]error{"K6-B 1.0.0": &ota.APIError{Code: "SIGNATURE_INVALID"}},
	}
	var progress []int
	out, err := RegisterFirmware(context.Background(), c, files, func(done, total int, _ string) {
		assert.Equal(t, len(files), total)
		progress = append(progress, done)
	})
	require.NoError(t, err)
	states := make([]string, len(out))
	for i, r := range out {
		states[i] = r.State
	}
	assert.Equal(t, []string{FirmwareSkipped, FirmwareRegistered, FirmwareFailed, FirmwareFailed, FirmwareSkipped}, states)
	assert.Equal(t, "서명이 없습니다. Vault로 서명해 다시 만들어 주십시오", out[2].Error)
	assert.Contains(t, out[3].Error, "서명이 맞지 않습니다")
	assert.Equal(t, []string{"K6-A 2.0.0", "K6-B 1.0.0"}, c.posted)
	assert.Equal(t, []int{0, 1, 2, 3, 4, 5}, progress)
}

func TestConfigCredentialsFromArguments(t *testing.T) {
	_, err := Config{OTAURL: "http://ota"}.OTA()
	assert.ErrorIs(t, err, ErrNoOTAToken)
	c, err := Config{OTAURL: "http://ota", OTAAdminToken: "t"}.OTA()
	require.NoError(t, err)
	assert.Equal(t, "t", c.Token)

	_, ok := Config{}.Grafana()
	assert.False(t, ok)
	g, ok := Config{GrafanaURL: "http://g", GrafanaToken: "gt"}.Grafana()
	assert.True(t, ok)
	assert.Equal(t, "gt", g.Token)

	pat, err := Vault{GitHubPAT: "pat"}.Signer().PAT()
	require.NoError(t, err)
	assert.Equal(t, "pat", pat)
}
