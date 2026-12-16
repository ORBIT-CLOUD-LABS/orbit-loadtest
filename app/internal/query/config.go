package query

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
)

// DefaultConfigPath는 래퍼 계정만 읽는 설정 파일 경로다. 분석 계정이 다른 파일을 가리키지 못하게
// 명령 인자·환경 변수로 바꾸지 않는다.
const DefaultConfigPath = "/etc/orbit-query/config.json"

// Config는 조회에 쓰는 주소와 읽기 전용 자격증명이다.
type Config struct {
	Grafana       GrafanaConfig       `json:"grafana"`
	Elasticsearch ElasticsearchConfig `json:"elasticsearch"`
	Astra         AstraConfig         `json:"astra"`
}

// GrafanaConfig는 Grafana 주소와 보기 전용(Viewer) 서비스 계정 토큰이다. Prometheus도 Grafana
// 데이터 소스 프록시로 읽는다.
type GrafanaConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// ElasticsearchConfig는 Elasticsearch 주소와 읽기 전용 계정이다. CACert가 비면 시스템 CA를 쓴다.
type ElasticsearchConfig struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
	CACert   string `json:"caCert"`
}

// AstraConfig는 astra에 읽기 명령만 되는 키(강제 명령)로 붙는 SSH 설정이다.
// kubectl get·logs와 서비스 로그(journalctl)는 astra에서 돈다.
type AstraConfig struct {
	Host           string `json:"host"`
	User           string `json:"user"`
	IdentityFile   string `json:"identityFile"`
	KnownHostsFile string `json:"knownHostsFile"`
}

// LoadConfig는 설정 파일을 읽는다. 래퍼 계정 말고도 읽을 수 있는 파일(그룹·다른 사용자 권한)이면 거부한다.
func LoadConfig(path string) (Config, error) {
	st, err := os.Stat(path)
	if err != nil {
		return Config{}, err
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return Config{}, fmt.Errorf("%s: 권한이 %v입니다. 래퍼 계정만 읽게 0600으로 둡니다", path, st.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return Config{}, fmt.Errorf("%s: 설정 형식이 아닙니다: %w", path, err)
	}
	return c, nil
}

// Secrets는 응답에 되비쳐 나와도 가려야 하는 자격증명 값이다.
func (c Config) Secrets() []string {
	return []string{c.Grafana.Token, c.Elasticsearch.Password}
}

// errNotConfigured는 그 조회에 필요한 설정이 비었을 때다.
var errNotConfigured = errors.New("설정 파일에 이 조회의 주소·자격증명이 없습니다")
