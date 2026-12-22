package runserver

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
)

// ErrNoFirmwareCredentials는 서명할 Vault나 등록할 OTA 관리 API 없이 펌웨어를 만들려 한 경우다.
var ErrNoFirmwareCredentials = errors.New("펌웨어를 서명·등록할 자격증명(Vault, OTA 관리자 토큰)이 없습니다")

// CheckFirmwareRequest는 r이 MakeFirmware가 받는 차종·버전·크기인지 본다. MakeFirmware가 임시 폴더로
// 바꾸는 r.Dir은 보지 않는다.
func CheckFirmwareRequest(r firmware.Request) error {
	r.Dir = os.TempDir()
	return r.Validate()
}

// MakeFirmware는 자동 회차의 서명·OTA 자격증명으로 r의 펌웨어를 만들어 등록한다(아래 MakeFirmware).
// 파일은 회차 폴더(Dir) 아래 임시 폴더에 둔다. 앞 회차 정리가 끝나지 않았으면(자동 회차가 도는 동안
// 포함) ErrRoundPending이다: 회차가 서버에 남은 펌웨어를 지우고 버전을 정하는 사이에 끼어들지 않는다.
func (rs *Rounds) MakeFirmware(ctx context.Context, r firmware.Request) ([]Registration, error) {
	if rs.Signer == nil || rs.OTA == nil {
		return nil, ErrNoFirmwareCredentials
	}
	p, err := rs.pending()
	if err != nil {
		return nil, fmt.Errorf("정리 대기 표시 읽기: %w", err)
	}
	if p != "" {
		return nil, fmt.Errorf("%w(%s)", ErrRoundPending, p)
	}
	return MakeFirmware(ctx, r, rs.Dir, rs.Signer, rs.OTA)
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
	dir, err := os.MkdirTemp(parent, "firmware-")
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
