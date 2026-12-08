package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/wailsapp/wails/v2/pkg/runtime"
)

const eventFWRegister = "firmware:register"

// FirmwareFromCSV는 Finder에서 firmware.csv를 골라 그 목록을 읽는다. 취소하면 빈 목록이다.
func (a *App) FirmwareFromCSV() ([]firmware.File, error) {
	p, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "firmware.csv 고르기", DefaultDirectory: expandHome(a.config().FirmwareDir),
		Filters: []runtime.FileFilter{{DisplayName: "펌웨어 목록 (*.csv)", Pattern: "*.csv"}},
	})
	if err != nil || p == "" {
		return nil, err
	}
	return firmware.ReadCSV(p)
}

// registered는 차종·버전별로 서버에 등록된(폐기되지 않은) 펌웨어다. 키는 "차종 버전"이다.
func registered(ctx context.Context, c ota.Client, files []firmware.File) (map[string]bool, error) {
	out := map[string]bool{}
	seen := map[string]bool{}
	for _, f := range files {
		if seen[f.Model] {
			continue
		}
		seen[f.Model] = true
		arts, err := c.Artifacts(ctx, f.Model)
		if err != nil {
			return nil, err
		}
		for _, x := range arts {
			if x.Status != "REVOKED" {
				out[x.Model+" "+x.Version] = true
			}
		}
	}
	return out, nil
}

// FirmwareServerStatus는 파일마다 서버 등록 여부다. 키는 "차종 버전"이다.
func (a *App) FirmwareServerStatus(files []firmware.File) (map[string]bool, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
	defer cancel()
	return registered(ctx, c, files)
}

// FirmwareRegistration은 파일 하나의 등록 결과다. State는 registered, skipped, failed다.
type FirmwareRegistration struct {
	Name       string `json:"name"`
	Model      string `json:"model"`
	Version    string `json:"version"`
	State      string `json:"state"`
	ArtifactID int64  `json:"artifactId,omitempty"`
	Error      string `json:"error,omitempty"`
}

// FirmwareRegisterProgress는 등록 중 진행 알림이다.
type FirmwareRegisterProgress struct {
	Done  int    `json:"done"`
	Total int    `json:"total"`
	Name  string `json:"name"`
}

// RegisterFirmware는 파일들을 서버에 차례로 올린다. 이미 등록된 차종·버전은 건너뛰고,
// 한 파일이 실패해도 나머지는 계속 올린 뒤 파일마다 결과를 돌려준다.
func (a *App) RegisterFirmware(files []firmware.File) ([]FirmwareRegistration, error) {
	c, err := a.otaAdmin()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(a.ctx, time.Hour)
	defer cancel()
	have, err := registered(ctx, c, files)
	if err != nil {
		return nil, err
	}
	out := make([]FirmwareRegistration, 0, len(files))
	for i, f := range files {
		runtime.EventsEmit(a.ctx, eventFWRegister, FirmwareRegisterProgress{Done: i, Total: len(files), Name: f.Name})
		r := FirmwareRegistration{Name: f.Name, Model: f.Model, Version: f.Version}
		switch {
		case have[f.Model+" "+f.Version]:
			r.State = "skipped"
		case f.Signature == "" || f.KeyID == "":
			r.State, r.Error = "failed", "서명이 없습니다. Vault로 서명해 다시 만들어 주십시오"
		default:
			id, err := c.RegisterArtifact(ctx, ota.NewArtifact{Path: f.Path, Model: f.Model, Version: f.Version, SHA256: f.SHA256, KeyID: f.KeyID, Signature: f.Signature})
			if err != nil {
				r.State, r.Error = "failed", registerError(err)
			} else {
				r.State, r.ArtifactID = "registered", id
				have[f.Model+" "+f.Version] = true
			}
		}
		out = append(out, r)
	}
	runtime.EventsEmit(a.ctx, eventFWRegister, FirmwareRegisterProgress{Done: len(files), Total: len(files)})
	return out, nil
}

// registerError는 서버 오류 코드를 사람이 읽을 말로 바꾼다.
func registerError(err error) string {
	var ae *ota.APIError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "ARTIFACT_VERSION_EXISTS":
			return "이미 같은 차종·버전이 있습니다"
		case "HASH_MISMATCH":
			return "sha256이 서버 계산과 다릅니다"
		case "SIGNATURE_INVALID":
			return "서명이 맞지 않습니다(차종·버전 표기, 키 버전 확인)"
		case "CONTENT_TOO_LARGE":
			return "파일이 서버 업로드 한도보다 큽니다"
		}
	}
	return fmt.Sprint(err)
}
