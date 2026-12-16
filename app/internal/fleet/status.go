package fleet

import (
	"bufio"
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// AgentState는 에이전트 상태 파일(state.json)에서 현황에 쓰는 값이다.
type AgentState struct {
	Status         string `json:"status"`
	CurrentVersion string `json:"current_version"`
	PendingUpdate  *struct {
		CampaignID    int64  `json:"campaign_id"`
		TargetVersion string `json:"target_version"`
		EdgeID        string `json:"edge_id"`
	} `json:"pending_update"`
	LastUpdate *struct {
		CampaignID    int64     `json:"campaign_id"`
		Result        string    `json:"result"`
		FailureReason string    `json:"failure_reason"`
		EdgeID        string    `json:"edge_id"`
		FinishedAt    time.Time `json:"finished_at"`
	} `json:"last_update"`
}

// VehicleStatus는 차량 한 대의 현황이다.
type VehicleStatus struct {
	ID             string `json:"id"`
	Batch          string `json:"batch"`
	Container      string `json:"container"`
	Network        string `json:"network"`
	Restarts       int    `json:"restarts"`
	Status         string `json:"status"`
	CurrentVersion string `json:"currentVersion"`
	TargetVersion  string `json:"targetVersion"`
	CampaignID     int64  `json:"campaignId"`
	EdgeID         string `json:"edgeId"`
	LastResult     string `json:"lastResult"`
	FailureReason  string `json:"failureReason"`
	// 차종·HW·지역·공장은 띄울 때 붙인 라벨이다. 라벨이 없던 옛 차량은 비어 있다.
	Model     string `json:"model"`
	HWVersion string `json:"hwVersion"`
	Region    string `json:"region"`
	Factory   string `json:"factory"`
	// 시각은 모두 유닉스 초다. 0은 모름이다.
	StartedAt        int64 `json:"startedAt"`        // 컨테이너가 마지막으로 켜진 때
	StateSince       int64 `json:"stateSince"`       // 상태 파일이 마지막으로 바뀐 때
	UpdateFinishedAt int64 `json:"updateFinishedAt"` // 마지막 업데이트가 끝난 때
}

// BatchSummary는 묶음 하나의 요약이다.
type BatchSummary struct {
	Name         string `json:"name"`
	AnnotationID string `json:"annotationId"`
	Total        int    `json:"total"`
	// Target은 띄우기에서 정한 대수다. 띄우는 중이거나 중단했으면 Total보다 크다.
	// 띄우기 값을 못 읽은 옛 묶음은 Total과 같다.
	Target    int            `json:"target"`
	Running   int            `json:"running"`
	Restarts  int            `json:"restarts"`
	ByStatus  map[string]int `json:"byStatus"`
	ByVersion map[string]int `json:"byVersion"`
	Succeeded int            `json:"succeeded"`
	Failed    int            `json:"failed"`
	ByFailure map[string]int `json:"byFailure"`
}

// Host는 io 자원 사용량이다.
type Host struct {
	Load1          float64 `json:"load1"`
	CPUs           int     `json:"cpus"`
	MemTotalBytes  int64   `json:"memTotalBytes"`
	MemAvailBytes  int64   `json:"memAvailBytes"`
	DiskTotalBytes int64   `json:"diskTotalBytes"`
	DiskUsedBytes  int64   `json:"diskUsedBytes"`
	// NetRxBytes·NetTxBytes는 켜진 유선 NIC(NICs)의 누적 바이트 합이다.
	NetRxBytes int64 `json:"netRxBytes"`
	NetTxBytes int64 `json:"netTxBytes"`
	// NetSpeedMbps는 유선 NIC 링크 속도의 합이다. 모르면 0이다.
	NetSpeedMbps int `json:"netSpeedMbps"`
	// NICs는 센 유선 NIC 이름이다(예 enp0s31f6).
	NICs []string `json:"nics"`
	// TempC는 CPU 패키지 온도(섭씨)다. 센서를 못 읽으면 0이다.
	TempC float64 `json:"tempC"`
	// TempCritC는 CPU가 알려 준 위험 온도다. 모르면 0이다.
	TempCritC float64 `json:"tempCritC"`
	Time      int64   `json:"time"`
}

// Snapshot은 현황 한 번 읽은 결과다.
type Snapshot struct {
	Vehicles []VehicleStatus `json:"vehicles"`
	Batches  []BatchSummary  `json:"batches"`
	Networks []string        `json:"networks"`
	Host     Host            `json:"host"`
	// SharedScenario는 io에 올라온 시나리오 진행 상태다. 없으면 nil이다.
	SharedScenario *SharedScenario `json:"sharedScenario,omitempty"`
	// Clients는 io에 붙어 있다고 알린 앱들이다(HeartbeatScript). 형식은 SharedScenario와 같다.
	Clients []SharedScenario `json:"clients,omitempty"`
	// Refresh는 관리자가 정한 앱별 새로고침 주기다. 없으면 nil이다.
	Refresh *RefreshRule `json:"refresh,omitempty"`
	// PartsAt은 조각마다 io에서 마지막으로 읽은 때(유닉스 밀리초)다. 이번에 안 읽은
	// 조각은 그때 읽은 내용을 그대로 보인다.
	PartsAt map[string]int64 `json:"partsAt,omitempty"`
}

// SharedScenario는 시나리오를 실행 중인 앱이 io에 올린 진행 상태다. ModTime은 io 시계로
// 마지막으로 쓴 때(유닉스 초)라, 같은 io 시계(Host.Time)와 견주어 멈춘 앱을 가려낸다.
type SharedScenario struct {
	ModTime int64           `json:"modTime"`
	Doc     json.RawMessage `json:"doc"`
}

// ParseSharedScenario는 sectionScenario 한 줄을 읽는다. 형식이 틀리면 nil이다.
func ParseSharedScenario(line string) *SharedScenario {
	ts, doc, ok := strings.Cut(strings.TrimSpace(line), "\t")
	if !ok {
		return nil
	}
	mod, err := strconv.ParseInt(ts, 10, 64)
	if err != nil || !json.Valid([]byte(doc)) {
		return nil
	}
	return &SharedScenario{ModTime: mod, Doc: json.RawMessage(doc)}
}

// SumBatches는 묶음 여러 개를 합친 현황이다. Name·AnnotationID는 비운다.
func SumBatches(batches []BatchSummary) BatchSummary {
	sum := BatchSummary{ByStatus: map[string]int{}, ByVersion: map[string]int{}, ByFailure: map[string]int{}}
	for _, b := range batches {
		sum.Total += b.Total
		sum.Target += b.Target
		sum.Running += b.Running
		sum.Restarts += b.Restarts
		sum.Succeeded += b.Succeeded
		sum.Failed += b.Failed
		for _, mm := range []struct{ to, from map[string]int }{{sum.ByStatus, b.ByStatus}, {sum.ByVersion, b.ByVersion}, {sum.ByFailure, b.ByFailure}} {
			for k, v := range mm.from {
				mm.to[k] += v
			}
		}
	}
	return sum
}

// ParseStatus는 StatusScript 출력을 읽는다.
func ParseStatus(out string) Snapshot {
	var (
		section   string
		vehicles  = map[string]*VehicleStatus{}
		annots    = map[string]string{}
		restarts  = map[string]int{}
		started   = map[string]int64{}
		states    = map[string]AgentState{}
		changed   = map[string]int64{}
		targets   = map[string]int{}
		snap      Snapshot
		hostLines []string
	)
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			section = strings.TrimSpace(line)
			continue
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		switch section {
		case sectionContainers:
			f := strings.Split(line, "\t")
			if len(f) < 4 {
				continue
			}
			v := &VehicleStatus{ID: f[0], Container: f[1], Batch: f[2], Network: f[3]}
			vehicles[v.ID] = v
			if len(f) > 4 && v.Batch != "" {
				annots[v.Batch] = f[4]
			}
			if len(f) > 8 {
				v.Model, v.HWVersion, v.Region, v.Factory = f[5], f[6], f[7], f[8]
			}
		case sectionRestarts:
			f := strings.Fields(line)
			if len(f) >= 2 {
				id := strings.TrimPrefix(f[0], "/")
				n, _ := strconv.Atoi(f[1])
				restarts[id] = n
				if len(f) >= 3 {
					started[id] = unixOrZero(f[2])
				}
			}
		case sectionStates:
			id, raw, ok := strings.Cut(line, "\t")
			if !ok {
				continue
			}
			if ts, rest, ok := strings.Cut(raw, "\t"); ok {
				if n, err := strconv.ParseInt(ts, 10, 64); err == nil {
					changed[id] = n
					raw = rest
				}
			}
			var st AgentState
			if json.Unmarshal([]byte(raw), &st) == nil {
				states[id] = st
			}
		case sectionTargets:
			batch, raw, ok := strings.Cut(line, "\t")
			var spec struct {
				Count int `json:"count"`
			}
			if ok && json.Unmarshal([]byte(raw), &spec) == nil {
				targets[batch] = spec.Count
			}
		case sectionNetworks:
			snap.Networks = append(snap.Networks, strings.TrimSpace(line))
		case sectionHost:
			hostLines = append(hostLines, line)
		case sectionScenario:
			snap.SharedScenario = ParseSharedScenario(line)
		case sectionRefresh:
			var r RefreshRule
			if json.Unmarshal([]byte(line), &r) == nil {
				snap.Refresh = &r
			}
		case sectionClients:
			if c := ParseSharedScenario(line); c != nil {
				snap.Clients = append(snap.Clients, *c)
			}
		}
	}

	for id, v := range vehicles {
		if v.Batch == "" {
			continue // 타이머 컨테이너
		}
		v.Restarts = restarts[id]
		v.StartedAt = started[id]
		v.StateSince = changed[id]
		if st, ok := states[id]; ok {
			v.Status = st.Status
			v.CurrentVersion = st.CurrentVersion
			if p := st.PendingUpdate; p != nil {
				v.CampaignID = p.CampaignID
				v.TargetVersion = p.TargetVersion
				v.EdgeID = p.EdgeID
			}
			if u := st.LastUpdate; u != nil {
				v.LastResult = u.Result
				v.FailureReason = u.FailureReason
				if !u.FinishedAt.IsZero() {
					v.UpdateFinishedAt = u.FinishedAt.Unix()
				}
				if v.EdgeID == "" {
					v.EdgeID = u.EdgeID
				}
				if v.CampaignID == 0 {
					v.CampaignID = u.CampaignID
				}
			}
		}
		snap.Vehicles = append(snap.Vehicles, *v)
	}
	sort.Slice(snap.Vehicles, func(i, j int) bool { return snap.Vehicles[i].ID < snap.Vehicles[j].ID })
	snap.Batches = summarize(snap.Vehicles, annots)
	for i := range snap.Batches {
		snap.Batches[i].Target = max(snap.Batches[i].Total, targets[snap.Batches[i].Name])
	}
	snap.Host = parseHost(hostLines)
	return snap
}

func summarize(vs []VehicleStatus, annots map[string]string) []BatchSummary {
	byName := map[string]*BatchSummary{}
	var order []string
	for _, v := range vs {
		b, ok := byName[v.Batch]
		if !ok {
			b = &BatchSummary{
				Name:         v.Batch,
				AnnotationID: annots[v.Batch],
				ByStatus:     map[string]int{},
				ByVersion:    map[string]int{},
				ByFailure:    map[string]int{},
			}
			byName[v.Batch] = b
			order = append(order, v.Batch)
		}
		b.Total++
		if v.Container == "running" {
			b.Running++
		}
		b.Restarts += v.Restarts
		status := v.Status
		if status == "" {
			status = "UNKNOWN"
		}
		b.ByStatus[status]++
		if v.CurrentVersion != "" {
			b.ByVersion[v.CurrentVersion]++
		}
		switch v.LastResult {
		case "SUCCEEDED":
			b.Succeeded++
		case "FAILED":
			b.Failed++
			b.ByFailure[v.FailureReason]++
		}
	}
	sort.Strings(order)
	out := make([]BatchSummary, 0, len(order))
	for _, n := range order {
		out = append(out, *byName[n])
	}
	return out
}

// unixOrZero는 Docker 시각(RFC 3339)을 유닉스 초로 바꾼다. 꺼진 적만 있는 컨테이너의
// 0001-01-01 같은 값이나 못 읽는 값은 0이다.
func unixOrZero(s string) int64 {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() < 2000 {
		return 0
	}
	return t.Unix()
}

func parseHost(lines []string) Host {
	var h Host
	for i, line := range lines {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch {
		case i == 0 && len(f) >= 1:
			h.Load1, _ = strconv.ParseFloat(f[0], 64)
		case i == 1:
			h.CPUs, _ = strconv.Atoi(f[0])
		case f[0] == "MemTotal:" && len(f) >= 2:
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			h.MemTotalBytes = kb * 1024
		case f[0] == "MemAvailable:" && len(f) >= 2:
			kb, _ := strconv.ParseInt(f[1], 10, 64)
			h.MemAvailBytes = kb * 1024
		case f[0] == "temp" && len(f) >= 3:
			milli, _ := strconv.ParseFloat(f[1], 64)
			crit, _ := strconv.ParseFloat(f[2], 64)
			h.TempC, h.TempCritC = milli/1000, crit/1000
		case f[0] == "nic" && len(f) >= 5:
			rx, _ := strconv.ParseInt(f[2], 10, 64)
			tx, _ := strconv.ParseInt(f[3], 10, 64)
			speed, _ := strconv.Atoi(f[4])
			h.NICs = append(h.NICs, f[1])
			h.NetRxBytes += rx
			h.NetTxBytes += tx
			if speed > 0 {
				h.NetSpeedMbps += speed
			}
		case len(f) >= 6 && strings.HasPrefix(f[0], "/"):
			h.DiskTotalBytes, _ = strconv.ParseInt(f[1], 10, 64)
			h.DiskUsedBytes, _ = strconv.ParseInt(f[2], 10, 64)
		case len(f) == 1 && i == len(lines)-1:
			h.Time, _ = strconv.ParseInt(f[0], 10, 64)
		}
	}
	return h
}

// NetworkUsage는 현황에서 네트워크 번호별 차량 수를 센다. 차량이 없는 기존
// 네트워크도 0으로 넣어, 다시 만들지 않게 한다.
func NetworkUsage(s Snapshot) map[int]int {
	used := map[int]int{}
	for _, n := range s.Networks {
		if i, ok := networkIndex(n); ok {
			used[i] += 0
		}
	}
	for _, v := range s.Vehicles {
		if i, ok := networkIndex(v.Network); ok {
			used[i]++
		}
	}
	return used
}

func networkIndex(name string) (int, bool) {
	if !strings.HasPrefix(name, NetworkPrefix) {
		return 0, false
	}
	i, err := strconv.Atoi(strings.TrimPrefix(name, NetworkPrefix))
	return i, err == nil
}

// BatchNames는 현황에 있는 묶음 이름들이다.
func BatchNames(s Snapshot) []string {
	names := make([]string, len(s.Batches))
	for i, b := range s.Batches {
		names[i] = b.Name
	}
	return names
}
