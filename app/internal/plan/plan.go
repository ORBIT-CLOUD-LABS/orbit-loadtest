package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// Plan은 계획 파일 하나다. 한 회차를 정한다.
type Plan struct {
	Scenario ScenarioChoice `json:"scenario"`
	// Faults는 넣을 장애다. 한 회차의 장애는 하나지만(12/16 결정) 목록으로 받아,
	// 둘 이상 적은 계획을 형식 오류가 아니라 검사(CheckSingleFault)에서 이유와 함께 거른다.
	Faults []FaultChoice `json:"faults,omitempty"`
	// Reason은 이 조합을 고른 이유다. 보고서에 계획 파일과 함께 남는다.
	Reason string `json:"reason"`
}

// ScenarioChoice는 고른 시나리오와 그 값이다. 쓰는 차량 묶음은 시나리오 항목이 정한다.
type ScenarioChoice struct {
	// Item은 목록의 시나리오 항목 ID다.
	Item   string `json:"item"`
	Target Target `json:"target"`
	// Version은 배포할 목표 버전이다.
	Version string `json:"version"`
	// FirmwareSizeMB는 배포할 펌웨어 크기다.
	FirmwareSizeMB int `json:"firmwareSizeMb"`
	// IntervalSec는 캠페인 사이 간격이다. 간격을 쓰지 않는 시나리오는 0이다.
	IntervalSec int `json:"intervalSec,omitempty"`
	// Values는 시나리오 단계 값(예: phases)이다. 항목 단계에 범위가 있는 값은 모두 골라야 한다.
	Values map[string]float64 `json:"values,omitempty"`
}

// Target은 캠페인 대상 조건이다. 빈 목록은 전체이고, 차종은 시나리오가 쓰는 묶음 안에서만 고른다.
type Target struct {
	Models            []string `json:"models,omitempty"`
	HWVersions        []string `json:"hwVersions,omitempty"`
	Regions           []string `json:"regions,omitempty"`
	Factories         []string `json:"factories,omitempty"`
	CurrentVersionMin string   `json:"currentVersionMin,omitempty"`
	CurrentVersionMax string   `json:"currentVersionMax,omitempty"`
}

// ModelsIn은 묶음 f에서 대상이 되는 차종이다. 차종 조건이 비면 묶음의 모든 차종이다. 시나리오는 이 차종마다
// 캠페인을 등록하고, 카나리 검사는 이 차종마다 서버 대상 차량 수를 묻는다.
func (t Target) ModelsIn(f catalog.Fleet) []string {
	if len(t.Models) > 0 {
		return t.Models
	}
	return f.ModelNames()
}

// FaultChoice는 고른 장애와 그 값이다.
type FaultChoice struct {
	// Item은 목록의 장애 항목 ID다(장애 종류).
	Item string `json:"item"`
	// Targets는 인프라 장애를 넣을 대상이다. 항목의 대상 가운데 maxTargets개까지 고른다.
	// 차량 장애는 대상 대신 값 vehicles(차량 수)를 고른다.
	Targets []string `json:"targets,omitempty"`
	// Values는 장애 값이다. 길이는 durationSec다. 항목에 범위가 있는 값은 모두 골라야 한다.
	Values map[string]float64 `json:"values,omitempty"`
	// At은 장애를 넣는 시각이다. 단위는 항목의 시점 기준(start면 분, progress면 %)을 따른다.
	At float64 `json:"at"`
}

// Combo는 연속 상한을 세는 조합(시나리오 · 장애)이다. 장애가 없으면 Fault가 비어 있다.
type Combo struct {
	Scenario string `json:"scenario"`
	Fault    string `json:"fault,omitempty"`
}

// Combo는 계획의 조합이다. 장애가 둘 이상이면 첫 장애로 센다(그런 계획은 검사에서 걸린다).
func (p Plan) Combo() Combo {
	c := Combo{Scenario: p.Scenario.Item}
	if len(p.Faults) > 0 {
		c.Fault = p.Faults[0].Item
	}
	return c
}

// Submission은 계획 폴더에서 읽은 계획 하나다.
type Submission struct {
	// File은 계획 파일 이름이다.
	File string
	// Author는 파일을 읽은 폴더로 정한 작성자다.
	Author catalog.Author
	// SubmittedAt은 파일을 넣은 시각(수정 시각)이다. 같은 작성자 안에서 먼저 넣은 것부터 돈다.
	SubmittedAt time.Time
	Plan        Plan
	// Raw는 계획 파일 내용 그대로다. 보고서에 남긴다.
	Raw []byte
}

// Parse는 계획 파일 내용을 읽는다. 모르는 필드(작성자 등 실행 서버가 정하는 값 포함)가 있으면 거부한다.
func Parse(r io.Reader) (Plan, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var p Plan
	if err := dec.Decode(&p); err != nil {
		return Plan{}, fmt.Errorf("계획 파일 형식이 아닙니다: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Plan{}, errors.New("계획 파일 형식이 아닙니다: JSON 값 뒤에 내용이 더 있습니다")
	}
	return p, nil
}

// Load는 계획 파일을 읽는다. author는 파일이 있던 폴더로 부른 쪽이 정한다.
func Load(path string, author catalog.Author) (Submission, error) {
	switch author {
	case catalog.AuthorHuman, catalog.AuthorClaude:
	default:
		return Submission{}, fmt.Errorf("모르는 작성자 %q", author)
	}
	f, err := os.Open(path)
	if err != nil {
		return Submission{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Submission{}, err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return Submission{}, err
	}
	p, err := Parse(bytes.NewReader(b))
	if err != nil {
		return Submission{}, fmt.Errorf("%s: %w", path, err)
	}
	return Submission{File: filepath.Base(path), Author: author, SubmittedAt: fi.ModTime(), Plan: p, Raw: b}, nil
}
