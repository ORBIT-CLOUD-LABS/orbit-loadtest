package runreport

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
)

// Conditions는 보고서에 남기는 시험 조건이다. 같은 조건끼리만 수치를 견줄 수 있어 함께 적는다.
type Conditions struct {
	// ScenarioFile은 시나리오 파일 이름이다.
	ScenarioFile string `json:"scenarioFile"`
	// Vehicles는 회차가 끝날 때 io에 있는 차량 수다.
	Vehicles int `json:"vehicles"`
	// Batches는 io 차량 묶음별 차량 수와 agent 이미지 태그다.
	Batches []BatchCondition `json:"batches,omitempty"`
	// ServerImages·EdgeImages는 구간에 돌던 OTA 서버(ota)·CDN Edge(cdn) 컨테이너 이미지("컨테이너 이미지")다.
	ServerImages []string `json:"serverImages,omitempty"`
	EdgeImages   []string `json:"edgeImages,omitempty"`
	// ImagesErr는 서버·Edge 이미지를 읽지 못한 이유다.
	ImagesErr string `json:"imagesError,omitempty"`
	// Access는 차량이 OTA 서버·CDN에 붙는 경로(접속 주소 고정 여부)다.
	Access string `json:"access"`
	// Launches는 구간에 돌던 차량 띄우기 기록(묶음·실제로 넣은 접속 주소)이다.
	Launches []rangereport.Pin `json:"launches,omitempty"`
}

// BatchCondition은 io 차량 묶음 하나의 조건이다.
type BatchCondition struct {
	Name     string `json:"name"`
	Vehicles int    `json:"vehicles"`
	// AgentImage는 묶음을 띄운 agent 이미지다. 읽지 못하면 비어 있다.
	AgentImage string `json:"agentImage,omitempty"`
}

// Images는 구간에 돌던 OTA 서버·CDN Edge 컨테이너 이미지를 kube-state-metrics의
// kube_pod_container_info로 읽는다. 구간 안에서 이미지가 바뀌었으면 둘 다 나온다.
// 이미지를 digest로 고정하면 image label에는 이미지 ID(sha256:…)만 남아, 매니페스트에
// 적은 이미지 문자열인 image_spec label을 읽고 버전이 보이게 정리한다(imageVersion).
func Images(ctx context.Context, src rangereport.Source, r rangereport.Range) (server, edge []string, err error) {
	q := fmt.Sprintf(`count by (namespace, container, image_spec) (last_over_time(kube_pod_container_info{namespace=~"ota|cdn"}[%s]))`,
		rangereport.PromDuration(r.To.Sub(r.From)))
	res, err := src.PromInstant(ctx, q, r.To)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range res {
		image := imageVersion(s.Metric["image_spec"])
		if image == "" {
			image = "(image_spec label 없음)"
		}
		img := s.Metric["container"] + " " + image
		switch s.Metric["namespace"] {
		case "ota":
			server = append(server, img)
		case "cdn":
			edge = append(edge, img)
		}
	}
	slices.Sort(server)
	slices.Sort(edge)
	return slices.Compact(server), slices.Compact(edge), nil
}

// imageVersion은 image_spec에서 태그가 있으면 digest를 떼고, 태그 없이 digest로만
// 고정한 이미지는 어느 이미지인지 구분되게 digest 앞 12자리를 남긴다.
func imageVersion(spec string) string {
	name, digest, ok := strings.Cut(spec, "@")
	if !ok || strings.Contains(name[strings.LastIndex(name, "/")+1:], ":") {
		return name
	}
	algo, hex, _ := strings.Cut(digest, ":")
	return name + "@" + algo + ":" + hex[:min(len(hex), 12)]
}
