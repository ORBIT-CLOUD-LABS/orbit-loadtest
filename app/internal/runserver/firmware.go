package runserver

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/firmware"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/vaultsign"
)

// signTimeout은 파일 하나의 서명·공개 키 조회에 쓰는 시간이다.
const signTimeout = time.Minute

// Signer는 펌웨어 서명에 쓰는 Vault Transit이다. Vault.Signer()가 채운다.
type Signer interface {
	Sign(ctx context.Context, payload []byte) (vaultsign.Signature, error)
	PublicKeys(ctx context.Context) (map[string]ed25519.PublicKey, error)
}

// GenerateFirmware는 r대로 가짜 펌웨어와 목록 firmware.csv를 만든다. s가 있으면 파일마다 Vault로
// 서명하고, 처음 한 번 받은 공개 키로 확인한 서명만 넣는다. 서버도 같은 공개 키로 확인하므로
// 여기서 통과하면 등록에서 서명 때문에 막히지 않는다. r.Sign은 s로 덮어쓴다.
func GenerateFirmware(ctx context.Context, r firmware.Request, s Signer, onFile func(done, total int, f firmware.File)) ([]firmware.File, error) {
	r.Sign = nil
	if s != nil {
		r.Sign = verifiedSigner(ctx, s)
	}
	return firmware.Generate(r, onFile)
}

func verifiedSigner(ctx context.Context, s Signer) func(firmware.File) (string, string, error) {
	var keys map[string]ed25519.PublicKey
	return func(f firmware.File) (string, string, error) {
		ctx, cancel := context.WithTimeout(ctx, signTimeout)
		defer cancel()
		payload := vaultsign.Payload(f.Model, f.Version, f.SHA256, f.Size)
		sig, err := s.Sign(ctx, payload)
		if err != nil {
			return "", "", err
		}
		if keys == nil {
			if keys, err = s.PublicKeys(ctx); err != nil {
				return "", "", fmt.Errorf("공개 키 조회: %w", err)
			}
		}
		if !vaultsign.Verify(keys[sig.KeyID], payload, sig) {
			return "", "", fmt.Errorf("Vault가 준 서명이 %s 공개 키로 확인되지 않는다", sig.KeyID)
		}
		return sig.KeyID, sig.Value, nil
	}
}

// ArtifactAdmin은 펌웨어 등록에 쓰는 OTA 관리 API다. ota.Client가 채운다.
type ArtifactAdmin interface {
	Artifacts(ctx context.Context, model string) ([]ota.Artifact, error)
	RegisterArtifact(ctx context.Context, a ota.NewArtifact) (int64, error)
}

// 펌웨어 등록 결과 상태(Registration.State)다.
const (
	FirmwareRegistered = "registered"
	FirmwareSkipped    = "skipped"
	FirmwareFailed     = "failed"
)

// Registration은 파일 하나의 등록 결과다. State는 FirmwareRegistered, FirmwareSkipped, FirmwareFailed다.
type Registration struct {
	Name       string `json:"name"`
	Model      string `json:"model"`
	Version    string `json:"version"`
	State      string `json:"state"`
	ArtifactID int64  `json:"artifactId,omitempty"`
	Error      string `json:"error,omitempty"`
}

// RegisterFirmware는 파일들을 서버에 차례로 올린다. 이미 등록된(폐기되지 않은) 차종·버전은
// 건너뛰고, 한 파일이 실패해도 나머지는 계속 올린 뒤 파일마다 결과를 돌려준다.
// onProgress는 파일마다 올리기 전과 모두 끝난 뒤에 불린다. nil이면 부르지 않는다.
func RegisterFirmware(ctx context.Context, c ArtifactAdmin, files []firmware.File, onProgress func(done, total int, name string)) ([]Registration, error) {
	have, err := registered(ctx, c, files)
	if err != nil {
		return nil, err
	}
	progress := func(done int, name string) {
		if onProgress != nil {
			onProgress(done, len(files), name)
		}
	}
	out := make([]Registration, 0, len(files))
	for i, f := range files {
		progress(i, f.Name)
		r := Registration{Name: f.Name, Model: f.Model, Version: f.Version}
		switch {
		case have[f.Model+" "+f.Version]:
			r.State = FirmwareSkipped
		case f.Signature == "" || f.KeyID == "":
			r.State, r.Error = FirmwareFailed, "서명이 없습니다. Vault로 서명해 다시 만들어 주십시오"
		default:
			id, err := c.RegisterArtifact(ctx, ota.NewArtifact{Path: f.Path, Model: f.Model, Version: f.Version, SHA256: f.SHA256, KeyID: f.KeyID, Signature: f.Signature})
			if err != nil {
				r.State, r.Error = FirmwareFailed, registerError(err)
			} else {
				r.State, r.ArtifactID = FirmwareRegistered, id
				have[f.Model+" "+f.Version] = true
			}
		}
		out = append(out, r)
	}
	progress(len(files), "")
	return out, nil
}

// registered는 차종·버전별로 서버에 등록된(폐기되지 않은) 펌웨어다. 키는 "차종 버전"이다.
func registered(ctx context.Context, c ArtifactAdmin, files []firmware.File) (map[string]bool, error) {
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
