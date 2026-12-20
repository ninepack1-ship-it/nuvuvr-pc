# NuvuVR PC 도우미

PC의 동영상 폴더를 같은 와이파이의 Meta Quest용 **NuvuVR** 앱에서 바로 스트리밍해 보게 해 주는 작은 Windows 트레이 프로그램입니다.
윈도우 계정·비밀번호나 폴더 공유 설정이 필요 없고, 처음 한 번 PC에 뜬 4자리 숫자를 헤드셋에 넣으면 연결됩니다.

**받기:** [최신 버전 (Windows zip)](https://github.com/ninepack1-ship-it/nuvuvr-pc/releases/latest/download/NuvuVR-PC-Helper-windows.zip) · [안내 페이지](https://ninepack1-ship-it.github.io/nuvuvr-pc/)

## 빌드

Go 1.22 이상: `cd helper && ./build.sh` → `NuvuVR-PC-Helper.exe`

## 동작

- UDP 47821: 헤드셋의 `NUVU_DISCOVER` 방송에 PC 이름으로 답함
- TCP 47820: 4자리 코드 페어링(5분, 5번 틀리면 새 코드), 토큰으로 폴더 목록과 파일(Range 지원) 제공
- 고른 폴더 밖의 파일은 열 수 없음. 설정은 `%APPDATA%\NuvuVR\pc-helper.json`
