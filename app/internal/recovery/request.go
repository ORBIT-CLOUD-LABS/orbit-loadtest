package recovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// Request는 복구 요청 파일 하나다. 복구 목록에서 하나를 골라 적는다.
type Request struct {
	// Action은 무엇을 할지(복구 목록의 action)다. 맞는 복구가 목록에 없으면 비운다.
	Action string `json:"action"`
	// Target은 어디에 할지다. 인프라 복구는 장애 대상, 캠페인 비활성은 캠페인 이름이고 차량 복구는 비운다.
	Target string `json:"target,omitempty"`
	// Reason은 고른 이유(읽은 원인)다. 보고서와 알림에 남는다.
	Reason string `json:"reason"`
}

// Submission은 요청 폴더에서 읽은 복구 요청 하나다.
type Submission struct {
	File string
	// Author는 파일을 읽은 폴더로 정한 작성자다.
	Author  catalog.Author
	Request Request
	// Raw는 요청 파일 내용 그대로다. 실행 서버가 보고서에 붙인다(plan.Run.Raw와 같다).
	Raw []byte
}

// Parse는 복구 요청 파일 내용을 읽는다. 모르는 필드(작성자 등 실행 서버가 정하는 값 포함)가 있으면 거부한다.
func Parse(r io.Reader) (Request, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var req Request
	if err := dec.Decode(&req); err != nil {
		return Request{}, fmt.Errorf("복구 요청 파일 형식이 아닙니다: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Request{}, errors.New("복구 요청 파일 형식이 아닙니다: JSON 값 뒤에 내용이 더 있습니다")
	}
	return req, nil
}

// Load는 복구 요청 파일을 읽는다. author는 파일이 있던 폴더로 부른 쪽이 정한다.
func Load(path string, author catalog.Author) (Submission, error) {
	switch author {
	case catalog.AuthorHuman, catalog.AuthorClaude:
	default:
		return Submission{}, fmt.Errorf("모르는 작성자 %q", author)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return Submission{}, err
	}
	req, err := Parse(bytes.NewReader(b))
	if err != nil {
		return Submission{}, fmt.Errorf("%s: %w", path, err)
	}
	return Submission{File: filepath.Base(path), Author: author, Request: req, Raw: b}, nil
}

// who는 알림·보고서에 쓰는 작성자 이름이다.
func who(a catalog.Author) string {
	if a == catalog.AuthorHuman {
		return "사람"
	}
	return "Claude"
}
