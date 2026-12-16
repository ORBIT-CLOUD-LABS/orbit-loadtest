package schedule

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// takeCatalogRequests는 Claude가 목록 추가 요청 폴더에 쓴 요청(*.json)을 이름 순으로 읽어 검사한다(catalog.Add).
// 통과하면 `신규`로 목록에 넣어 목록 파일에 남기고, 결과(추가·거부)를 알린 뒤 요청을 done·rejected로 옮긴다.
// 일정 루프 안에서만 부르므로 목록(s.Catalog)을 함께 쓰는 계획 검사와 겹치지 않는다.
func (s *Scheduler) takeCatalogRequests(ctx context.Context) {
	dir := s.Config.Standing.CatalogRequestDir
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		s.notify(ctx, fmt.Sprintf("목록 추가 요청 폴더 %s를 읽지 못했습니다: %v", dir, err))
		return
	}
	cfg := catalog.Config{MaxAddsPerDay: s.Config.Standing.MaxCatalogAddsPerDay, Limits: s.Config.Limits.Values}
	names := []string{}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for _, name := range names {
		path := filepath.Join(dir, name)
		var ev catalog.Event
		req, err := catalog.LoadRequest(path)
		if err != nil {
			ev = catalog.Event{Kind: catalog.EventRejected, ItemID: name, Problems: []string{err.Error()}, At: s.now()}
		} else {
			ev = s.Catalog.Add(req, cfg, s.now())
		}
		if ev.Kind == catalog.EventAdded {
			if p := s.keepAdded(); len(p) > 0 {
				// 남기지 못하거나 다시 뜰 때 걸릴 항목은 빼고 거부로 알린다.
				s.Catalog.Items = s.Catalog.Items[:len(s.Catalog.Items)-1]
				ev = catalog.Event{Kind: catalog.EventRejected, ItemID: req.ID, Reason: req.Reason, Problems: p, At: s.now()}
			}
		}
		msg := ev.Message()
		to := rejectedDir
		if ev.Kind == catalog.EventAdded {
			to = doneDir
		}
		if err := movePlan(path, to); err != nil {
			msg += fmt.Sprintf("\n(요청 파일을 옮기지 못했습니다: %v)", err)
		}
		s.notify(ctx, msg)
	}
}

// keepAdded는 방금 목록에 넣은 항목을 목록 파일에 남긴다. 남기지 못하면 그 이유다. 차량 묶음 구성(layoutFile)에
// 없는 묶음이 목록에 남으면 다시 뜰 때 구성 검사에 걸려 실행 서버가 뜨지 못하므로 남기지 않는다.
func (s *Scheduler) keepAdded() []string {
	if s.Layout != nil {
		if p := s.Layout.Validate(s.Catalog); len(p) > 0 {
			return append([]string{"차량 묶음 구성과 맞지 않습니다"}, p...)
		}
	}
	if err := s.Catalog.Save(s.CatalogPath); err != nil {
		return []string{fmt.Sprintf("목록 파일 저장 실패: %v", err)}
	}
	return nil
}
