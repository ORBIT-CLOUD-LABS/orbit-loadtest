package schedule

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
)

// 계획 폴더 안에서 돌린 계획과 걸린 계획을 옮겨 두는 폴더다. 같은 계획을 다시 돌리지 않게 한다.
const (
	doneDir     = "done"
	rejectedDir = "rejected"
)

// planFile은 계획 폴더에서 읽은 계획 하나와 그 경로다.
type planFile struct {
	sub  plan.Submission
	path string
}

// readPlans는 사람·Claude 계획 폴더의 계획 파일(*.json)을 실행할 순서(plan.Order)로 읽는다.
// 형식이 틀린 파일은 bad로 따로 돌려준다(걸린 계획처럼 옮기고 알린다).
func (s *Scheduler) readPlans() (plans []planFile, bad map[string]error, err error) {
	bad = map[string]error{}
	var subs []plan.Submission
	paths := map[string]string{}
	for _, d := range []struct {
		dir    string
		author catalog.Author
	}{{s.Config.Standing.HumanDir, catalog.AuthorHuman}, {s.Config.Standing.ClaudeDir, catalog.AuthorClaude}} {
		if d.dir == "" {
			continue
		}
		entries, rerr := os.ReadDir(d.dir)
		if errors.Is(rerr, os.ErrNotExist) {
			continue
		}
		if rerr != nil {
			return nil, nil, fmt.Errorf("계획 폴더 %s: %w", d.dir, rerr)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
				continue
			}
			path := filepath.Join(d.dir, e.Name())
			sub, lerr := plan.Load(path, d.author)
			if lerr != nil {
				bad[path] = lerr
				continue
			}
			paths[string(d.author)+"/"+sub.File] = path
			subs = append(subs, sub)
		}
	}
	plan.Order(subs)
	for _, sub := range subs {
		plans = append(plans, planFile{sub: sub, path: paths[string(sub.Author)+"/"+sub.File]})
	}
	return plans, bad, nil
}

// movePlan은 계획 파일을 같은 폴더 안 sub 폴더(done, rejected)로 옮긴다.
func movePlan(path, sub string) error {
	dir := filepath.Join(filepath.Dir(path), sub)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	return os.Rename(path, filepath.Join(dir, filepath.Base(path)))
}
