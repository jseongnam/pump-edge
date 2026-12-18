## 시연 영상
[시연 영상 보기 (약 70초)]

https://github.com/user-attachments/assets/04c2ac02-ed46-472e-a5eb-be84446e61b3


## Windows x64 빠른 실행

Python 3.11 또는 3.12를 설치한 뒤 START.cmd를 실행하세요. 첫 실행 시 인터넷으로 PyTorch와 NumPy를 설치합니다. START.cmd --record는 촬영 화면, START.cmd --check는 연결 검증 후 종료입니다. Python 포트는 자동 배정합니다. 자동으로 열린 탭을 사용하세요. Ctrl+C로 종료합니다. Go와 웹 소스를 수정하면 go build -o pump-edge.exe . 로 다시 빌드하세요.

# 냉각수 펌프 유량 예측과 시간별 배관 저항 보정

Go 서비스가 센서 측정값을 SQLite에 기록하고 설정한 주기에 맞춰 배관 저항을 추정합니다. 유량 예측은 저장된 최신 저항으로 즉시 계산합니다. Python은 선택 사항이며 논문 모델의 추론 프로세스로 사용합니다.

## 언어 선택

| 후보 | 이 프로젝트에서의 판단 |
|---|---|
| Go | 센서 게이트웨이가 HTTP로 데이터를 전달하는 서버에 적합합니다. 수집, 정각 스케줄, 수치 검증과 API를 하나의 Windows 또는 Linux 바이너리로 배포할 수 있습니다. |
| C#/.NET | 현장에 .NET 기반 SCADA/게이트웨이가 있거나 OPC UA 직접 연동과 기존 태그 모델 재사용이 중요한 경우 우선 검토할 언어입니다. OPC Foundation의 .NET 구현이 있습니다. |
| Python | PyTorch 모델과 학습 파이프라인을 재사용하기 좋습니다. 모델 로딩과 추론을 선택적 프로세스로 실행합니다. |

현재 설비나 벤더 SDK가 지정되지 않아 HTTP 게이트웨이를 가정하고 Go를 선택했습니다. 실시간 PLC 제어 대신 측정값을 받아 감시와 유량 예측에 사용하는 서비스입니다. Python이 중단되어도 Go의 데이터 수집, 보정, 수치 계산은 계속 실행됩니다.

[Go HTTP 패키지](https://pkg.go.dev/net/http) · [OPC Foundation 구현 목록](https://opcfoundation.org/developer-tools/samples-and-tools-unified-architecture)

파일럿 설정과 추가 실험은 [OPERATIONS.md](OPERATIONS.md)를 참고하세요. 기본 예측은 해석해입니다.

## 실행

Go 1.23 이상이 필요합니다. Windows PowerShell과 Linux에서 다음 명령으로 실행할 수 있습니다.

```text
go run . simulate -hours 72 -out simulation.csv
go run . serve -db pump.db
```

단일 실행 파일이 필요하면 `go build -o pump-edge.exe .`를 실행하세요. Linux에서는 출력 파일명을 `pump-edge`로 지정하면 됩니다. 기본 저장소는 한 배관 구간에 대응하는 SQLite 파일입니다. 배관마다 독립된 설정과 DB를 사용하세요.

### 포트폴리오 데모 · 실제 20초마다 저항 갱신

압축을 푼 `pump-edge` 폴더에서 Windows CMD로 실행합니다. Go 1.23 이상이 필요합니다.

```cmd
go version
go mod download
go test ./...
go run . serve -demo -addr 127.0.0.1:8081
```

브라우저에서 [127.0.0.1:8081](http://127.0.0.1:8081/)을 열면 데모 재생 화면이 자동으로 열립니다. 기본 6배속은 **실제 약 20초마다 저항을 보정**하며 10분 분량의 데이터를 약 100초에 재생합니다. 센서 데이터상의 보정 창은 2분입니다. 원래 속도로 비교하려면 `-demo-speed 1`을 붙입니다. CMD에서 `Ctrl+C`로 종료하고 같은 명령을 다시 실행하면 처음부터 재생합니다.

- 내장 CSV는 2초 간격의 합성 센서값 301개입니다. 이렇게 생성된 관측으로 과거 2분의 유량과 수두손실을 보정하고, 창 경계의 신규 관측값이 들어오기 전에 저항을 적용합니다. `true_b`는 합성 시나리오에 설정된 기준값입니다.
- 대시보드의 세 선은 합성 센서 유량, 초기 저항 고정 예측, 당시 갱신 저항으로 계산한 예측입니다. 첫 보정 시점부터 같은 관측값에 대해 두 방법의 누적 MAE를 집계합니다. **비교 CSV 내보내기**에서 차트 데이터와 평가 포함 여부를 확인할 수 있습니다.
- **수치해법과 학습 모델 벤치마크**를 열면 저장된 합성 이차식 CPU 측정 결과를 볼 수 있습니다. 이 데모의 저항 추정 기능은 Go에서 실행됩니다. 실시간 학습 모델 추론은 아래 절차로 시뮬레이션에서 실행합니다.
- 별도 CSV를 쓰려면 내장 CSV와 같은 헤더, 2초 간격, 2분의 정수배 길이로 만든 뒤 `-demo-file 경로.csv`를 붙입니다. 데모는 임시 메모리 DB를 사용합니다.

`go run . evaluate-drift`는 기본 드리프트, 센서 누락, 센서 편향 세 시나리오를 평가합니다. CLI는 합성 저항의 참값으로 계산한 노이즈 없는 유량에 비교하며 대시보드는 합성 센서 관측값과 비교합니다.

#### Windows CMD에서 실제 모델 연결

가중치가 포함되어 있습니다. Python 3.10 이상으로 새 CMD에서 아래를 실행하고 창을 열어 둡니다.

```cmd
py -3 -m venv .venv
.venv\Scripts\python.exe -m pip install -r requirements-ml.txt
set "PUMP_WARM_INITIALIZER=mlp"
.venv\Scripts\python.exe model_bridge.py --plugin learned_pump --port 8091
```

두 번째 CMD에서 같은 폴더로 이동한 뒤 아래를 실행합니다. 기존 8081 데모 서버는 먼저 종료합니다.

```cmd
go run . serve -demo -addr 127.0.0.1:8081 -model-url http://127.0.0.1:8091/candidate
```

대시보드에서 **시뮬레이션 → Warm start + Newton**을 선택합니다. **실제 사용 해법**과 **검증 잔차**로 모델이 사용됐는지 확인합니다. 브리지를 종료한 뒤 운전 조건을 바꾸면 이분법으로 전환됩니다.

#### 벤치마크 다시 실행

```cmd
.venv\Scripts\python.exe pump_ml.py benchmark --out artifacts/benchmark_reproduced.csv
```

기본 대시보드 표는 첨부된 `artifacts/benchmark.csv`를 읽습니다. 대시보드에 재측정 결과를 표시하려면 위 명령의 출력 경로를 `artifacts/benchmark.csv`로 지정하고 Go 서버를 다시 실행합니다. 빌드한 EXE는 다시 빌드해야 합니다. 학습 명령과 지표 정의는 [TRAINING.md](TRAINING.md)에 있습니다.

### 실시간 관제 화면

서버를 시작하고 브라우저에서 [127.0.0.1:8080](http://127.0.0.1:8080/)을 여세요. 대시보드는 Go에 포함되어 별도 프런트엔드 설치 없이 동작합니다. SSH로 Ubuntu에서 실행 중이라면 Windows의 새 터미널에서 `ssh -L 8080:127.0.0.1:8080 사용자@서버`를 실행하고, SSH 터미널을 열어 둔 상태로 Windows 브라우저에서 같은 주소를 엽니다.

- **시뮬레이션**에서는 회전수 비율과 밸브 개도를 변경하면 Go가 유량을 계산합니다. 배관 모식도 위 점의 이동 속도가 결과에 따라 바뀌고, 정지나 밸브 닫힘에서는 이동이 멈춥니다. 조작값은 브라우저의 시뮬레이션 요청에만 적용됩니다.
- **실측 모니터링**은 기존 `POST /readings`으로 수신한 SQLite 측정값을 2초 간격으로 조회합니다. 가동 장비를 전환하는 버튼은 시뮬레이션 화면에만 있습니다. 최신 샘플이 30초 이상 오래됐거나 서버 연결이 끊기면 흐름 이동은 멈추고 마지막 수신값과 상태를 표시합니다. 30초 기준은 기존 데모의 10초 센서 주기 가정에 맞춘 값입니다.
- **유량 추이와 CSV**는 화면별 데이터 출처를 표시합니다. 실측 화면은 최대 120개 최근 측정값, 시뮬레이션 화면은 현재 브라우저 세션의 최근 예측값을 제공합니다.
- 화면의 모식도는 프로젝트의 폐회로 개념도입니다. 실제 공장 배관도와 운영 상태 태그의 연결은 설치할 설비에 맞춰야 합니다.

Ubuntu에서 실측 화면을 확인하는 테스트 입력입니다. 아래 요청은 현재 시각의 예제 측정값을 저장하므로, 점검 후 제거해도 되는 별도 테스트 DB에서 실행하세요.

```bash
go run . serve -db dashboard-demo.db
```

새 터미널에서 다음을 실행하고 브라우저에서 **실측 모니터링**을 선택합니다.

```bash
curl -fsS http://127.0.0.1:8080/readings \
  -H 'Content-Type: application/json' \
  -d "$(printf '{"at":"%s","flow_m3h":24,"pipe_head_loss_m":5.8,"operating_state":"pump-1"}' "$(date -u +%FT%TZ)")"
```

기존 DB를 계속 쓸 때는 `-db /기존/경로/pump.db`처럼 기존 파일의 절대경로를 지정하세요. 프런트엔드는 같은 Go 서비스에서 제공되며 기존 API 경로는 그대로 사용할 수 있습니다.

### Windows PowerShell에서 센서 입력과 예측 요청

```powershell
$reading = @{
    at = (Get-Date).ToUniversalTime().ToString("o")
    flow_m3h = 24.0
    pipe_head_loss_m = 5.8
    operating_state = "pump-1:speed-0.9:valve-0.8"
} | ConvertTo-Json

Invoke-RestMethod http://127.0.0.1:8080/readings -Method Post -ContentType "application/json" -Body $reading
Invoke-RestMethod http://127.0.0.1:8080/calibration

$prediction = @{
    speed_ratio = 0.9
    valve_opening = 0.8
    method = "bisection"
} | ConvertTo-Json

Invoke-RestMethod http://127.0.0.1:8080/predict -Method Post -ContentType "application/json" -Body $prediction
```

| 입력 | 의미 |
|---|---|
| `at` | 센서에서 측정한 RFC 3339 시각. UTC 또는 시간대 오프셋 포함 |
| `flow_m3h` | 보정하려는 배관 구간의 체적 유량, m³/h |
| `pipe_head_loss_m` | 해당 구간의 수두손실, m. 밸브 손실을 별도 항으로 적용하므로 배관 구간에는 그 밸브를 포함하지 않습니다 |
| `operating_state` | 펌프·속도 설정·밸브 설정 등 변경 시 값이 달라지는 상태 키. 순간 센서값으로 상태 키를 만들면 안 됩니다 |

현장에서는 센서/히스토리언 어댑터가 수두 환산과 태그 매핑을 한 뒤 `POST /readings`로 전달합니다. 압력 탭 높이와 관 단면이 서로 같다면 수두손실은 `(상류 압력 - 하류 압력) / (밀도 × 중력가속도)`입니다. 그 밖의 경우에는 높이와 속도수두 차이도 반영합니다. 모델 서비스는 운전점 예측을 반환하며 설비 설정을 쓰는 API가 없습니다. 공장 네트워크에서 사용할 때는 현장 게이트웨이의 데이터 인증, 접근 제어와 TLS 구성을 적용하세요. 이 예제는 로컬호스트에서 시작합니다.

## 시간별 갱신

- **센서 수집**. 기본 예시는 10초마다 측정합니다. 같은 센서 시각과 같은 내용의 재전송은 중복으로 처리하고, 같은 시각에 내용이 다르면 HTTP 409를 반환합니다.
- **정각에 갱신**. UTC 기준 직전 한 시간에 측정됐고 해당 창이 끝나기 전에 수신된 데이터만 이용합니다. 한국 시간에서도 정각이 같습니다. 재시작하면 완료되지 않은 시간창을 처리합니다.
- **정상 구간으로 추정**. 운전상태가 바뀌거나 30초 넘게 측정이 끊긴 뒤의 첫 30초, 저유량, 유량 편차가 5%를 넘는 1분 블록을 제외합니다. 한 블록에는 적격 샘플 4개 이상이 필요합니다. 채택한 블록의 대표 유량과 수두로 계산한 `ΔH/Q²`의 중앙값을 씁니다.
- **갱신 보류**. 정상 블록이 5개 미만이거나 새 저항이 이전 값에서 25%를 초과해 벗어나면 이전 값을 유지합니다. 이 기준과 물리 계수의 기본값은 데모용입니다. 현장 적용 전 데이터로 기준을 정하세요. 정비 후 설비가 바뀌어 기준을 다시 잡는 경우에는 보정값을 확인한 뒤 새 DB에서 시작할 수 있습니다.
- **장기 시뮬레이션**. 배관 저항을 72시간 동안 서서히 55% 높이고 측정 노이즈와 이상치를 추가합니다. 매 시각 이전 데이터로 갱신한 저항으로 다음 시간대 유량을 예측하고, 최초 저항 고정 방식과 MAE를 비교합니다. 72시간과 55%는 합성 실험 설정입니다.

미리 정해진 데모 브래킷에서 펌프 식은 `H0·s² − (a + b + b_valve/u²)·Q² = 0`입니다. `serve -help`로 펌프 계수와 초기 저항, 최대 유량 등의 옵션을 확인할 수 있습니다. 완전 차단 또는 펌프 정지는 별도 경계 조건으로 유량 0을 반환합니다.

## WHUT CSV

```text
go run . whut data/1bengzc.csv data/2bengzc.csv
go run . whut -help
```

첫 명령은 원본 행 수와 유량·압력 센서값의 누락 여부를 확인합니다. 저항을 추정하려면 `-pressure-to-pa`, `-flow-to-m3h`, `-inlet pre1` 또는 `pre2`, `-flow-column flow1` 또는 `flow2`를 실제 센서 메타데이터에 맞게 지정합니다. 필요시 `-head-offset`으로 높이 및 일정한 수두 보정값을 지정합니다. 예를 들어 센서 매뉴얼이 압력 MPa와 유량 L/s를 확인해주면 각각 `1000000`, `3.6`입니다. WHUT 공개 설명으로 확인되지 않은 단위나 압력 탭 위치는 기본값으로 가정하지 않습니다. 파일의 타임스탬프 형식이 달라, 이 오프라인 명령은 명목 10 Hz와 CSV 행 순서로 1분 블록을 구성합니다.

원본 출처는 [WHUT Pipeline Test Bench Dataset](https://github.com/WHUTBIN/WHUTpipelines-dataset)입니다.

## Python 모델 연결

이 버전에는 펌프용 초기화기 5종과 Taylor 회귀 헤드 3종의 학습 코드가 포함됩니다. 모델 구조, 학습 실행, 비교표는 [TRAINING.md](TRAINING.md)를 참조하세요.

```text
python model_bridge.py --plugin my_pump_model --port 8091
go run . serve -model-url http://127.0.0.1:8091/candidate
```

Python에 `my_pump_model.py`의 `candidate(payload)`를 구현하세요. 모델 가중치는 모듈 초기화에서 한 번 읽고, 모델별 입력 변환과 추론을 함수 안에서 수행합니다. `payload`에는 다음 항목이 들어옵니다.

| 키 | 값 |
|---|---|
| `intent` | `taylor` 또는 `warm_start` |
| `head_intercept_m` | 해당 요청의 `H0·s²` |
| `quadratic_coefficient` | 해당 요청의 `a + b + b_valve/u²` |
| `max_flow_m3h` | 해 탐색 구간의 상한 |
| `operating_inputs` | 속도 비율과 밸브 개도 |
| `calibration` | 현재 배관 저항과 갱신 상태 |

함수는 유량 후보 하나를 m³/h 단위의 수로 반환합니다. Taylor 방식의 후보가 여러 개면 어댑터에서 원래 식의 잔차를 기준으로 선택하세요. Go는 `taylor` 후보를 원식으로 직접 검증하고, `warm_start` 후보는 범위를 지키는 Newton 반복으로 보정합니다. Python 응답 지연, 오류, 범위 초과 또는 검증 실패는 이분법으로 전환하며 응답의 `method_used`와 `fallback_reason`으로 확인할 수 있습니다.

논문 원본 체크포인트를 연결하려면 해당 모델의 입력 변환과 추론이 필요합니다. 이 패키지에서 학습한 펌프 전용 모델은 `learned_pump`로 실행할 수 있습니다. 기본 실행에는 이분법과 해석해 비교 모드가 포함되며, Python 없이 수집·보정·예측이 동작합니다. `simulate`에서 출력하는 MAE는 시간별 저항 보정 효과입니다. AI 해법 비교는 `pump_ml.py benchmark`를 사용하세요.

## 코드

- `main.go` HTTP API와 정각 스케줄러
- `dashboard.go` 화면 제공과 관제용 조회 API
- `web/` 배관 애니메이션, 유량 차트와 조작 화면
- `store.go` SQLite 수집·갱신 저장 및 재시작 복구
- `calibration.go` 정상 구간 집계 및 저항 추정
- `pump.go` 펌프 식, 수치해법, Python 모델 연결
- `simulation.go` 장기 실험과 WHUT 검사
- `model_bridge.py` Python 모델 실행용 로컬 HTTP 어댑터
- `calibration_test.go` 측정값의 수신 시각과 재시작을 검증하는 회귀 테스트
