// Package store는 앱 설정과 부하 설정 프리셋을 Mac 사용자 설정 폴더에 저장한다.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
)

// Config는 앱 설정이다. 비밀값은 여기 두지 않는다(Grafana 토큰은 키체인).
type Config struct {
	SSHHost        string `json:"sshHost"`
	GrafanaURL     string `json:"grafanaUrl"`
	OTAURL         string `json:"otaUrl"`
	AgentImage     string `json:"agentImage"`
	DockerCLIImage string `json:"dockerCliImage"`
	NetshootImage  string `json:"netshootImage"`
	EnvFile        string `json:"envFile"`
	// PinnedAddress(접속 주소 고정)는 차량 컨테이너의 OTA 서버·CDN 이름에 넣을 IPv4다.
	// fw 바깥 VIP를 넣으면 실제 차량처럼 fw의 주소 변환을 거친다. 비우면 io에서 이름을 푼다.
	PinnedAddress string `json:"pinnedAddress"`
	ReportDir     string `json:"reportDir"`
	// FirmwareDir는 설정의 펌웨어 만들기가 파일을 저장하는 Mac 폴더다.
	FirmwareDir string `json:"firmwareDir"`
	// VaultAddr와 VaultCACert는 펌웨어 서명(Vault Transit)에 쓴다. 토큰은
	// orbit-ssh-setup.sh가 둔 ~/.orbit/vault-token과 키체인 GitHub PAT를 쓴다.
	VaultAddr      string `json:"vaultAddr"`
	VaultCACert    string `json:"vaultCaCert"`
	RefreshSeconds int    `json:"refreshSeconds"`
	// ScenarioDir는 캠페인 시나리오를 마지막으로 열거나 저장한 폴더다. Finder 창이 여기서 열린다.
	ScenarioDir string `json:"scenarioDir,omitempty"`
	// DefaultMix는 띄우기 화면의 차량 분포 기본값이다.
	DefaultMix []fleet.MixEntry `json:"defaultMix"`
	// UseRunServer면 시나리오 실행·조작과 지연·손실 장애를 io 실행 서버(orbit-runserver)에 맡긴다.
	// 끄면 예전처럼 앱 안에서 실행한다. 실행 서버로 옮겨 가는 동안 둘 다 쓸 수 있게 둔 설정이다.
	UseRunServer bool `json:"useRunServer"`
}

// DefaultConfig는 처음 실행할 때 쓰는 값이다.
func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	return Config{
		SSHHost:        "orbit@io.orbit-labs.space",
		GrafanaURL:     "https://grafana.orbit-labs.space",
		OTAURL:         "https://ota.orbit-labs.space",
		AgentImage:     "ghcr.io/orbit-cloud-labs/orbit-vehicle-agent",
		DockerCLIImage: "docker:29-cli",
		NetshootImage:  "nicolaka/netshoot:v0.17",
		EnvFile:        "/etc/orbit-loadtest/agent.env",
		ReportDir:      filepath.Join(home, "Documents", "orbit-loadtest"),
		FirmwareDir:    filepath.Join(home, "Downloads", "orbit-firmware"),
		VaultAddr:      "https://vault.orbit-labs.space:8200",
		VaultCACert:    filepath.Join(home, ".orbit", "vault-ca.crt"),
		RefreshSeconds: DefaultRefreshSeconds,
		DefaultMix:     []fleet.MixEntry{DefaultMixEntry()},
	}
}

// DefaultMixEntry는 차량 분포를 정하지 않았을 때 쓰는 한 줄이다.
func DefaultMixEntry() fleet.MixEntry {
	return fleet.MixEntry{Model: "LOADTEST", HWVersion: "hw1", Region: "KR", Factory: "LOADTEST", Percent: 100}
}

// Store는 Dir 아래 config.json, presets.json을 읽고 쓴다.
type Store struct {
	Dir string
}

// Default는 사용자 설정 폴더(macOS: ~/Library/Application Support/orbit-loadtest)를 쓴다.
func Default() (Store, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return Store{}, err
	}
	return Store{Dir: filepath.Join(base, "orbit-loadtest")}, nil
}

// LoadConfig는 설정을 읽는다. 파일이 없으면 기본값이다.
// 현황 한 번에 io에서 모든 차량 컨테이너를 docker ps·inspect로 훑으므로, 수천 대에서
// 짧게 돌리면 dockerd·containerd가 CPU를 다 쓴다(2,000대·3초에서 load 12/12코어).
// 그래서 기본은 30초로 두고, 차량이 적을 때만 5초까지 줄일 수 있게 한다.
const (
	DefaultRefreshSeconds = 30
	MinRefreshSeconds     = 5
)

func (s Store) LoadConfig() (Config, error) {
	c := DefaultConfig()
	if err := s.read("config.json", &c); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return c, err
	}
	if c.RefreshSeconds < MinRefreshSeconds {
		c.RefreshSeconds = MinRefreshSeconds
	}
	if c.OTAURL == "" {
		c.OTAURL = DefaultConfig().OTAURL
	}
	if c.FirmwareDir == "" {
		c.FirmwareDir = DefaultConfig().FirmwareDir
	}
	if c.VaultAddr == "" {
		c.VaultAddr = DefaultConfig().VaultAddr
	}
	if c.VaultCACert == "" {
		c.VaultCACert = DefaultConfig().VaultCACert
	}
	if len(c.DefaultMix) == 0 {
		c.DefaultMix = []fleet.MixEntry{DefaultMixEntry()}
	}
	return c, nil
}

// Annotation은 앱에서 시작하고 아직 마감하지 않은 Grafana 구간이다. 앱을 껐다
// 켜도 이어서 마감할 수 있게 annotation.json에 둔다.
type Annotation struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	StartedAt int64  `json:"startedAt"`
}

// OpenAnnotation은 열린 구간을 읽는다. 없으면 ok가 false다.
func (s Store) OpenAnnotation() (a Annotation, ok bool, err error) {
	if err := s.read("annotation.json", &a); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return a, false, nil
		}
		return a, false, err
	}
	return a, a.ID != "", nil
}

// SaveOpenAnnotation은 열린 구간을 저장한다.
func (s Store) SaveOpenAnnotation(a Annotation) error { return s.write("annotation.json", a) }

// ClearOpenAnnotation은 마감한 구간을 지운다.
func (s Store) ClearOpenAnnotation() error {
	err := os.Remove(filepath.Join(s.Dir, "annotation.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// WindowState는 앱 창의 크기·위치·상태다. 다음에 켤 때 그대로 연다.
type WindowState struct {
	Width       int  `json:"width"`
	Height      int  `json:"height"`
	X           int  `json:"x"`
	Y           int  `json:"y"`
	HasPosition bool `json:"hasPosition"`
	Maximised   bool `json:"maximised"`
	Fullscreen  bool `json:"fullscreen"`
}

// LoadWindow는 남긴 창 상태를 읽는다. 없으면 ok가 false다.
func (s Store) LoadWindow() (w WindowState, ok bool, err error) {
	if err := s.read("window.json", &w); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return WindowState{}, false, nil
		}
		return WindowState{}, false, err
	}
	return w, true, nil
}

// SaveWindow는 창 상태를 남긴다.
func (s Store) SaveWindow(w WindowState) error { return s.write("window.json", w) }

// LastSpec은 마지막으로 띄운 부하 설정을 반환한다. 없으면 ok가 false다.
func (s Store) LastSpec() (spec fleet.Spec, ok bool, err error) {
	if err := s.read("last.json", &spec); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return spec, false, nil
		}
		return spec, false, err
	}
	return spec, true, nil
}

// SaveLastSpec은 띄운 부하 설정을 다음 실행의 기본값으로 저장한다.
func (s Store) SaveLastSpec(spec fleet.Spec) error { return s.write("last.json", spec) }

// SaveConfig는 설정을 쓴다.
func (s Store) SaveConfig(c Config) error { return s.write("config.json", c) }

// Presets는 저장된 부하 설정을 이름순으로 반환한다.
func (s Store) Presets() ([]Preset, error) {
	m := map[string]fleet.Spec{}
	if err := s.read("presets.json", &m); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	out := make([]Preset, 0, len(m))
	for name, spec := range m {
		out = append(out, Preset{Name: name, Spec: spec})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Preset은 이름 붙인 부하 설정이다.
type Preset struct {
	Name string     `json:"name"`
	Spec fleet.Spec `json:"spec"`
}

// SavePreset은 같은 이름이 있으면 덮어쓴다.
func (s Store) SavePreset(name string, spec fleet.Spec) error {
	if name == "" {
		return fmt.Errorf("프리셋 이름이 비어 있다")
	}
	return s.updatePresets(func(m map[string]fleet.Spec) { m[name] = spec })
}

// DeletePreset은 프리셋을 지운다.
func (s Store) DeletePreset(name string) error {
	return s.updatePresets(func(m map[string]fleet.Spec) { delete(m, name) })
}

func (s Store) updatePresets(change func(map[string]fleet.Spec)) error {
	m := map[string]fleet.Spec{}
	if err := s.read("presets.json", &m); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	change(m)
	return s.write("presets.json", m)
}

func (s Store) read(name string, v any) error {
	data, err := os.ReadFile(filepath.Join(s.Dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func (s Store) write(name string, v any) error {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.Dir, name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.Dir, name))
}

// scenarioRunFile은 캠페인 시나리오 실행 상태다. 앱을 다시 켜도 실행을 이어 간다.
const scenarioRunFile = "scenario-run.json"

// LoadScenarioRun은 저장해 둔 시나리오 실행 상태를 v에 읽는다. 없으면 ok가 false다.
func (s Store) LoadScenarioRun(v any) (ok bool, err error) {
	err = s.read(scenarioRunFile, v)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// SaveScenarioRun은 시나리오 실행 상태를 저장한다.
func (s Store) SaveScenarioRun(v any) error { return s.write(scenarioRunFile, v) }
