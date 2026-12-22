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
	// Dir은 아래에서 임시 폴더로 바꾼다. 폴더를 만들기 전에 나머지 옵션을 먼저 확인한다.
	r.Dir = os.TempDir()
	if err := r.Validate(); err != nil {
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
