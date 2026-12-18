package grafana

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

// 패널 사진 크기와 시간대다. 장애 검증 기록지 양식("Grafana 링크와 패널 사진")과 같다.
const (
	renderWidth  = 1000
	renderHeight = 500
	renderTZ     = "Asia/Seoul"
	// renderLimit은 PNG 한 장의 크기 한도다. 1000×500 패널은 수백 KB다.
	renderLimit = 8 << 20
	// renderTimeout은 한 장을 기다리는 시간이다. 렌더러가 Chrome으로 대시보드를 열고 그린다.
	renderTimeout = 90 * time.Second
)

// KST는 렌더 시간대(renderTZ)와 같은 시간대다. 사진에 붙이는 시각(파일 이름, 사진 목록 구간)은 이것으로 적어야
// 사진 축과 맞는다. 한국은 서머타임이 없어 고정 시차로 둔다.
var KST = time.FixedZone("KST", 9*60*60)

var pngSignature = []byte("\x89PNG\r\n\x1a\n")

// PanelPath는 대시보드 uid의 패널 하나를 from~to 구간으로 여는 주소(BaseURL 뒤)다.
func PanelPath(uid string, panelID int, from, to time.Time) string {
	return fmt.Sprintf("/d/%s?from=%d&to=%d&viewPanel=%d", url.PathEscape(uid), from.UnixMilli(), to.UnixMilli(), panelID)
}

// RenderPanel은 대시보드 uid의 패널 하나를 from~to 구간의 PNG로 받는다. Grafana 이미지 렌더러가 있어야 한다.
func (c Client) RenderPanel(ctx context.Context, uid string, panelID int, from, to time.Time) ([]byte, error) {
	q := url.Values{
		"panelId": {strconv.Itoa(panelID)},
		"width":   {strconv.Itoa(renderWidth)},
		"height":  {strconv.Itoa(renderHeight)},
		"from":    {strconv.FormatInt(from.UnixMilli(), 10)},
		"to":      {strconv.FormatInt(to.UnixMilli(), 10)},
		"tz":      {renderTZ},
	}
	var png []byte
	path := "/render/d-solo/" + url.PathEscape(uid) + "/x?" + q.Encode()
	if err := c.send(ctx, http.MethodGet, path, "", nil, renderLimit, renderTimeout, &png); err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(png, pngSignature) {
		return nil, fmt.Errorf("grafana render %s 패널 %d: PNG가 아닌 응답(%d바이트)", uid, panelID, len(png))
	}
	if len(png) >= renderLimit { // 한도에서 잘렸다
		return nil, fmt.Errorf("grafana render %s 패널 %d: 사진이 %d바이트 한도를 넘음", uid, panelID, renderLimit)
	}
	return png, nil
}
