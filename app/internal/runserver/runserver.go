// Package runserver는 io 실행 서버가 쓰는 흐름(펌웨어 만들기·서명·등록, 서버 정리, 시나리오 실행기 연결,
// 큐의 시나리오 작업 실행과 보고서)이다.
// 관리 앱(main 패키지)과 같은 일을 하지만 Wails와 키체인에 묶이지 않고 internal 부품만 쓴다.
// 자격증명은 Config로 받는다. 앱의 흐름을 고치면 이 패키지도 함께 본다.
package runserver

import (
	"errors"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/grafana"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/ota"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/vaultsign"
)

// Config는 실행 서버가 부르는 서버 주소와 자격증명이다. 키체인을 읽지 않고 부르는 쪽이 채운다.
type Config struct {
	OTAURL string
	// OTAAdminToken은 OTA 서버 관리자 토큰이다. 펌웨어·캠페인·차량 기록 정리와 시나리오 실행에 쓴다.
	OTAAdminToken string
	GrafanaURL    string
	// GrafanaToken은 annotation 쓰기 권한이 있는 Grafana 서비스 계정 토큰이다. 시나리오 핀에 쓴다.
	GrafanaToken string
	Vault        Vault
}

// Vault는 펌웨어 서명에 쓰는 Vault 주소와 로그인 수단이다.
// TokenFile의 토큰이 살아 있으면 그것을 쓰고, 없거나 만료됐으면 GitHubPAT로 새로 받는다.
type Vault struct {
	Addr   string
	CACert string
	// TokenFile은 Vault 토큰을 읽고 새로 받은 토큰을 저장하는 파일이다. 비면 GitHubPAT로만 로그인한다.
	TokenFile string
	GitHubPAT string
}

// ErrNoOTAToken은 OTA 관리자 토큰이 비어 있을 때다.
var ErrNoOTAToken = errors.New("OTA 관리자 토큰이 없습니다")

// OTA는 관리자 토큰으로 만든 OTA 서버 클라이언트다. 토큰이 비면 ErrNoOTAToken이다.
func (c Config) OTA() (ota.Client, error) {
	if c.OTAAdminToken == "" {
		return ota.Client{}, ErrNoOTAToken
	}
	return ota.Client{BaseURL: c.OTAURL, Token: c.OTAAdminToken}, nil
}

// Grafana는 Grafana 클라이언트다. 토큰이 비면 거짓이다.
func (c Config) Grafana() (grafana.Client, bool) {
	if c.GrafanaToken == "" {
		return grafana.Client{}, false
	}
	return grafana.Client{BaseURL: c.GrafanaURL, Token: c.GrafanaToken}, true
}

// Signer는 Vault 서명 클라이언트다. 처음 서명할 때 로그인한다.
func (v Vault) Signer() *vaultsign.Client {
	return &vaultsign.Client{
		Addr: v.Addr, CACert: v.CACert, TokenFile: v.TokenFile,
		PAT: func() (string, error) { return v.GitHubPAT, nil },
	}
}
