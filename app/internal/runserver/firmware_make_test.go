package runserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// statArtifacts는 올릴 때 파일이 디스크에 있었는지 적는 등록 API 가짜다.
type statArtifacts struct {
	fakeArtifacts
	onDisk []bool
}

func (f *statArtifacts) RegisterArtifact(ctx context.Context, a ota.NewArtifact) (int64, error) {
	_, err := os.Stat(a.Path)
	f.onDisk = append(f.onDisk, err == nil)
	return f.fakeArtifacts.RegisterArtifact(ctx, a)
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	left, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, left, "임시 펌웨어 폴더가 남았다")
}

func TestMakeFirmwareRegistersAndRemovesFiles(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "data")
	c := &statArtifacts{fakeArtifacts: fakeArtifacts{
		have: []ota.Artifact{{Model: "K6-A", Version: "1.0.0", Status: "ACTIVE"}},
	}}
	out, err := MakeFirmware(context.Background(), request(""), parent, newFakeVault(t), c)
	require.NoError(t, err)
	assert.Equal(t, []Registration{
		{Name: "K6-A-1.0.0.bin", Model: "K6-A", Version: "1.0.0", State: FirmwareSkipped},
		{Name: "K6-B-1.0.0.bin", Model: "K6-B", Version: "1.0.0", State: FirmwareRegistered, ArtifactID: 1},
	}, out)
	assert.Equal(t, []string{"K6-B 1.0.0"}, c.posted)
	assert.Equal(t, []bool{true}, c.onDisk, "올리는 동안에는 파일이 있어야 한다")
	assertEmptyDir(t, parent)
}

func TestMakeFirmwareReportsFailedFile(t *testing.T) {
	parent := t.TempDir()
	c := &fakeArtifacts{regErr: map[string]error{"K6-A 1.0.0": &ota.APIError{Code: "HASH_MISMATCH"}}}
	out, err := MakeFirmware(context.Background(), request(""), parent, newFakeVault(t), c)
	require.NoError(t, err, "파일 하나의 실패는 결과에 담는다")
	require.Len(t, out, 2)
	assert.Equal(t, FirmwareFailed, out[0].State)
	assert.Contains(t, out[0].Error, "sha256")
	assert.Equal(t, FirmwareRegistered, out[1].State)
	assertEmptyDir(t, parent)
}

func TestMakeFirmwareSignFailureUploadsNothing(t *testing.T) {
	parent := t.TempDir()
	v := newFakeVault(t)
	v.wrongKey = true
	c := &fakeArtifacts{}
	_, err := MakeFirmware(context.Background(), request(""), parent, v, c)
	assert.ErrorContains(t, err, "펌웨어 만들기·서명")
	assert.Empty(t, c.posted)
	assertEmptyDir(t, parent)
}

// listFailArtifacts는 등록된 펌웨어 조회가 실패하는 등록 API 가짜다.
type listFailArtifacts struct{ fakeArtifacts }

func (*listFailArtifacts) Artifacts(context.Context, string) ([]ota.Artifact, error) {
	return nil, errors.New("OTA 서버 응답 없음")
}

func TestMakeFirmwareRegisterErrorRemovesFiles(t *testing.T) {
	parent := t.TempDir()
	_, err := MakeFirmware(context.Background(), request(""), parent, newFakeVault(t), &listFailArtifacts{})
	assert.ErrorContains(t, err, "펌웨어 등록")
	assertEmptyDir(t, parent)
}

func TestMakeFirmwareRejectsBadRequestBeforeCreating(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "data")
	c := &fakeArtifacts{}
	bad := []firmware.Request{
		{Models: []string{"K6-A"}, Versions: []string{"1.0"}, SizeMB: 1},
		{Models: []string{"K6-A"}, Versions: []string{"1.0.0"}, SizeMB: firmware.MaxSizeMB + 1},
		{Versions: []string{"1.0.0"}, SizeMB: 1},
	}
	for _, r := range bad {
		_, err := MakeFirmware(context.Background(), r, parent, newFakeVault(t), c)
		assert.Error(t, err)
	}
	assert.Empty(t, c.posted)
	assert.NoDirExists(t, parent, "잘못된 요청은 아무것도 만들지 않는다")
}

func TestRoundsMakeFirmware(t *testing.T) {
	rs, log, _ := newRounds(t)
	out, err := rs.MakeFirmware(context.Background(), request(""))
	require.NoError(t, err)
	require.Len(t, out, 2)
	assert.Equal(t, FirmwareRegistered, out[0].State)
	assert.Equal(t, []string{"register K6-A 1.0.0", "register K6-B 1.0.0"}, log.calls)
	assertEmptyDir(t, rs.Dir)

	// 자동 회차가 돌거나 정리가 끝나지 않았으면 만들지 않는다.
	require.NoError(t, os.WriteFile(rs.pendingPath(), []byte("RUN\n"), 0o644))
	_, err = rs.MakeFirmware(context.Background(), request(""))
	assert.ErrorIs(t, err, ErrRoundPending)
	assert.ErrorContains(t, err, "RUN")
	assert.Len(t, log.calls, 2)

	// Edge 토큰이 없어 자동 회차를 못 돌리는 서버도 서명·OTA만 있으면 만든다.
	rs, _, _ = newRounds(t)
	rs.Edge = nil
	_, err = rs.MakeFirmware(context.Background(), request(""))
	require.NoError(t, err)
	rs.Signer = nil
	_, err = rs.MakeFirmware(context.Background(), request(""))
	assert.ErrorIs(t, err, ErrNoFirmwareCredentials)
}

// 만들기는 한 번에 하나만 돈다. 도는 동안 시작한 자동 회차는 정리 대기 표시를 남기기 전에 기다린다.
func TestRoundsMakeFirmwareOneAtATime(t *testing.T) {
	rs, log, _ := newRounds(t, vehicle("a1", "K6-A", "1.0.0", "running"), vehicle("b1", "K6-B", "1.0.0", "running"))
	rs.firmwareMu.Lock() // 앞 만들기가 도는 중
	_, err := rs.MakeFirmware(context.Background(), request(""))
	assert.ErrorIs(t, err, ErrFirmwareBusy)
	assert.Empty(t, log.calls)

	prepared := make(chan error, 1)
	go func() {
		_, _, err := rs.Prepare(context.Background(), "RUN", twoModelScenario(), AutoRound{SizeMB: 1}, noLog)
		prepared <- err
	}()
	select {
	case err := <-prepared:
		t.Fatalf("만들기가 끝나기 전에 회차 준비가 끝났다: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	assert.NoFileExists(t, rs.pendingPath(), "만들기가 도는 동안에는 정리 대기 표시를 남기지 않는다")

	rs.firmwareMu.Unlock()
	require.NoError(t, <-prepared)
	_, err = rs.MakeFirmware(context.Background(), request(""))
	assert.ErrorIs(t, err, ErrRoundPending)
}

// 만드는 중에 서버가 꺼져 남은 임시 폴더는 다음 만들기가 지운다. 회차 폴더는 건드리지 않는다.
func TestRoundsMakeFirmwareRemovesStaleFiles(t *testing.T) {
	rs, _, _ := newRounds(t)
	stale := filepath.Join(rs.Dir, firmwareTempPrefix+"123")
	require.NoError(t, os.MkdirAll(stale, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(stale, "K6-A-1.0.0.bin"), []byte("x"), 0o644))
	round := filepath.Join(rs.Dir, "RUN", firmwareDir)
	require.NoError(t, os.MkdirAll(round, 0o755))

	_, err := rs.MakeFirmware(context.Background(), request(""))
	require.NoError(t, err)
	assert.NoDirExists(t, stale)
	assert.DirExists(t, round)
}

func TestMakeFirmwareNeedsCredentials(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "data")
	_, err := MakeFirmware(context.Background(), request(""), parent, nil, &fakeArtifacts{})
	assert.ErrorIs(t, err, ErrNoFirmwareCredentials)
	_, err = MakeFirmware(context.Background(), request(""), parent, newFakeVault(t), nil)
	assert.ErrorIs(t, err, ErrNoFirmwareCredentials)
	assert.NoDirExists(t, parent)
}
