// Package analysis는 실행 서버가 io 분석 계정(orbit-analysis)의 Claude Code를 headless(`claude -p`)로
// 부르는 길이다(#108).
//
// 실행 서버는 NoNewPrivileges라 sudo로 분석 계정이 될 수 없고, 분석 계정은 실행 서버 API에 붙지 못한다.
// 그래서 실행 서버는 systemd 소켓(orbit-analysis.socket, 실행 서버 계정만 붙음)에 요청 한 줄을 쓰고,
// systemd가 분석 계정으로 띄운 orbit-analysis@.service(cmd/orbit-analysis)가 정한 명령·제한 시간으로
// Claude Code를 부른다. Claude가 남긴 기록(stream-json)은 같은 소켓으로 돌아와 실행 서버가 분석 계정이
// 쓰지 못하는 곳에 남기고, 허용한 조회 명령·쓰기 폴더 밖의 도구 사용이 있었는지 검사한다.
//
// Claude는 분석 쓰기 폴더에만 결과를 쓴다. 회차 분석은 분석 문서·요약(Result), 다음 회차 계획 파일(plan),
// 필요하면 목록 추가 요청(catalog.Request)이고, 복구 고르기는 복구 요청(recovery.Request)이다.
// 실행 서버는 그 파일을 읽어 검사한 뒤에만 쓴다.
package analysis
