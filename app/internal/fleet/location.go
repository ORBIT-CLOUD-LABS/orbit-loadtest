package fleet

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
)

// spreadCities는 위도·경도를 넣지 않았을 때 차량을 나눠 둘 도시다. CDN Edge가
// 있는 세 곳이라 차량이 가까운 Edge를 고르는 흐름을 함께 볼 수 있다.
var spreadCities = []struct {
	Name     string
	Lat, Lon float64
}{
	{"seoul", 37.5665, 126.9780},
	{"daejeon", 36.3504, 127.3845},
	{"busan", 35.1796, 129.0756},
}

// SpreadLocation은 차량 번호로 도시를 돌아가며 고르고, 차량 ID 해시로 도시
// 중심에서 몇 km 안쪽으로 흩어 놓은 위도·경도를 반환한다. 같은 ID는 늘 같은 자리다.
func SpreadLocation(vehicleID string) (lat, lon string) {
	n := 0
	if i := strings.LastIndex(vehicleID, "-"); i >= 0 {
		n, _ = strconv.Atoi(vehicleID[i+1:])
	}
	c := spreadCities[(max(n, 1)-1)%len(spreadCities)]
	h := fnv.New64a()
	_, _ = h.Write([]byte(vehicleID))
	sum := h.Sum64()
	dLat := (float64(sum&0xffff)/0xffff - 0.5) * 0.1        // ±0.05도, 약 ±5.5km
	dLon := (float64((sum>>16)&0xffff)/0xffff - 0.5) * 0.12 // ±0.06도, 약 ±5.5km
	return fmt.Sprintf("%.5f", c.Lat+dLat), fmt.Sprintf("%.5f", c.Lon+dLon)
}
