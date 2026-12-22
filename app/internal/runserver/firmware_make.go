package runserver

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
)

// ErrNoFirmwareCredentials는 서명할 Vault나 등록할 OTA 관리 API 없이 펌웨어를 만들려 한 경우다.
var ErrNoFirmwareCredentials = errors.New("펌웨어를 서명·등록할 자격증명(Vault, OTA 관리자 토큰)이 없습니다")

// ErrFirmwareBusy는 앞 펌웨어 만들기가 끝나지 않았는데 또 만들려 한 경우다.
var ErrFirmwareBusy = errors.New("다른 펌웨어 만들기가 돌고 있습니다")

// firmwareTempPrefix는 MakeFirmware가 파일을 두는 임시 폴더 이름의 앞부분이다.
const firmwareTempPrefix = "firmware-"

// CheckFirmwareRequest는 r이 MakeFirmware가 받는 차종·버전·크기인지 본다. MakeFirmware가 임시 폴더로
// 바꾸는 r.Dir은 보지 않는다.
func CheckFirmwareRequest(r firmware.Request) error {
	r.Dir = os.TempDir()
	return r.Validate()
}

// MakeFirmware는 자동 회차의 서명·OTA 자격증명으로 r의 펌웨어를 만들어 등록한다(아래 MakeFirmware).
// 파일은 회차 폴더(Dir) 아래 임시 폴더에 둔다. 앞 회차 정리가 끝나지 않았으면(자동 회차가 도는 동안
// 포함) ErrRoundPending이다: 회차가 서버에 남은 펌웨어를 지우고 버전을 정하는 사이에 끼어들지 않는다.
// 한 번에 하나만 돌고, 도는 동안 또 부르면 ErrFirmwareBusy다. 그동안 시작한 자동 회차는 만들기가 끝나기를
// 기다린 뒤 자기 펌웨어를 등록한다(Prepare).
func (rs *Rounds) MakeFirmware(ctx context.Context, r firmware.Request) ([]Registration, error) {
	if rs.Signer == nil || rs.OTA == nil {
		return nil, ErrNoFirmwareCredentials
	}
	if !rs.firmwareMu.TryLock() {
		return nil, ErrFirmwareBusy
	}
	defer rs.firmwareMu.Unlock()
	p, err := rs.pending()
	if err != nil {
		return nil, fmt.Errorf("정리 대기 표시 읽기: %w", err)
	}
	if p != "" {
		return nil, fmt.Errorf("%w(%s)", ErrRoundPending, p)
	}
	rs.removeStaleFirmware()
	return MakeFirmware(ctx, r, rs.Dir, rs.Signer, rs.OTA)
}

// removeStaleFirmware는 앞 만들기가 도는 중에 서버가 꺼져 회차 폴더에 남은 임시 펌웨어 폴더를 지운다.
// 만들기는 한 번에 하나만 돌므로(firmwareMu) 남아 있는 것은 모두 끝난 요청의 것이다. 지우지 못해도
// 만들기는 이어 간다.
func (rs *Rounds) removeStaleFirmware() {
	if rs.Dir == "" {
		return
	}
	stale, _ := filepath.Glob(filepath.Join(rs.Dir, firmwareTempPrefix+"*"))
	for _, d := range stale {
		_ = os.RemoveAll(d)
	}
}

// MakeFirmware는 r의 차종×버전 펌웨어를 만들어 s로 서명하고 c로 서버에 등록한 뒤, 파일마다 결과를
// 돌려준다. 파일은 parent 아래 임시 폴더에 만들고, 등록이 끝나면 성공·실패와 상관없이 지운다.
// parent가 비어 있으면 시스템 임시 폴더를 쓴다. r.Dir과 r.Sign은 쓰지 않는다.
//
// 이미 등록된 차종·버전은 FirmwareSkipped, 한 파일의 등록 실패는 FirmwareFailed로 결과에 담고 오류로
// 돌려주지 않는다. 오류는 요청이 맞지 않거나, 만들기·서명이 실패했거나, 등록된 펌웨어 조회가 실패한
// 경우다. 요청이 맞지 않으면 아무것도 만들지 않는다.
func MakeFirmware(ctx context.Context, r firmware.Request, parent string, s Signer, c ArtifactAdmin) ([]Registration, error) {
	if s == nil || c == nil {
		return nil, ErrNoFirmwareCredentials
	}
	if err := CheckFirmwareRequest(r); err != nil {
		return nil, err
	}
	if parent != "" {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			return nil, err
		}
	}
	dir, err := os.MkdirTemp(parent, firmwareTempPrefix)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir) // 서버에 올렸으니 io 디스크를 비운다
	r.Dir = dir

	files, err := GenerateFirmware(ctx, r, s, nil)
	if err != nil {
		return nil, fmt.Errorf("펌웨어 만들기·서명: %w", err)
	}
	out, err := RegisterFirmware(ctx, c, files, nil)
	if err != nil {
		return nil, fmt.Errorf("펌웨어 등록: %w", err)
	}
	return out, nil
}
