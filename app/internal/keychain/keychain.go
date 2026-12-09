// Package keychain은 Grafana 토큰과 OTA 관리자 토큰을 OS의 비밀 저장소에 둔다.
// Mac은 키체인(security 명령), Windows는 자격 증명 관리자를 쓴다.
package keychain

// Item은 키체인 항목 하나다.
type Item struct{ service, account string }

var (
	// Grafana는 annotation을 쓰는 Grafana 서비스 계정 토큰이다.
	Grafana = Item{"orbit-loadtest-grafana", "grafana"}
	// OTAAdmin은 서버에서 차량을 지우는 OTA 서버 관리자 토큰이다.
	OTAAdmin = Item{"orbit-loadtest-ota-admin", "ota-admin"}
	// GitHubPAT는 orbit-infrastructure의 orbit-ssh-setup.sh가 넣는 GitHub PAT다.
	// Vault 토큰이 만료됐을 때 GitHub 로그인에 쓴다. 이 앱은 읽기만 한다.
	GitHubPAT = Item{"orbit-github-pat", ""}
)
