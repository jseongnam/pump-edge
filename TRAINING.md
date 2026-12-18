# 펌프 운전점 모델 학습과 비교

Go 서비스가 푸는 `F(Q) = h − kQ² = 0`을 사용합니다. `h = H0·s²`, `k = a + b + b_valve/u²`이고, 입력은 `h`, `k`, 유효 유량의 상한입니다. 유량 단위는 m³/h, 수두 단위는 m입니다. 펌프 정지와 밸브 완전 폐쇄는 Go 서비스가 경계조건으로 처리합니다.

## 모델 구성

| 비교 그룹 | 구성 | 통제 항목 |
|---|---|---|
| Newton 초기화기 | Transformer, MLP, BiGRU, BiLSTM, Transformer–BiGRU | 입력 스칼라 3개, 구간 레이블, 1순위 구간 중심 디코딩, 보호 Newton, 잔차 검증 |
| Taylor 직접예측 | Transformer + MLP / ANN / LSTM | 같은 Transformer, 상위 후보 구간 3개, 같은 2차 Taylor 계수, 같은 잔차 순위 및 통과 기준 |
| 수치 기준선 | 해석해, 이분법, 중점에서 시작하는 보호 Newton | 같은 수식, 유효 유량 범위, 테스트 입력과 허용오차 |

이전 펌프 버전의 MLP 초기화기는 유량을 연속값으로 예측했습니다. 이 버전에서는 초기화기 다섯 개 모두 유효 유량 범위를 기본 24개 구간으로 나눠 같은 구간 분류 목표를 학습합니다. BiGRU와 BiLSTM이 읽는 시퀀스는 센서 시계열 대신 식의 세 입력 필드입니다. Hybrid는 Transformer 인코더 뒤에 BiGRU를 붙인 모델입니다. 모델 폭과 파라미터 수 차이는 CSV에 기록합니다.

Taylor 회귀에서는 구간 분류기와 회귀 헤드를 별도로 학습합니다. 세 회귀 헤드는 후보 구간 안의 상대 위치 하나를 반환합니다. ANN은 BatchNorm과 dropout을 사용하는 완전연결 구조이고, LSTM은 차수 순서대로 세 Taylor 계수를 처리합니다. 현재 2차 펌프 방정식에는 계수 3개가 필요하므로 두 논문의 실험 구조를 이 도메인에 맞게 적용했습니다.

## 전체 실행

ZIP의 `pump-edge` 폴더에서 실행하세요. Python 3.10 이상과 PyTorch, NumPy가 필요합니다.

```bash
python -m pip install -r requirements-ml.txt
python pump_ml.py train --epochs 1000 --patience 100
python pump_ml.py benchmark
```

GPU를 사용하려면 학습 명령에 `--device cuda`를 붙입니다. 최대 1,000 epoch와 patience 100은 모델별로 적용됩니다. 모델마다 검증 손실이 가장 낮았던 가중치가 `artifacts/pump_models.pt`에 저장되고, 테스트 비교표는 `artifacts/benchmark.csv`에 생성됩니다. 기본값은 학습 설비 192개, 검증 48개, 테스트 48개입니다. 설비별로 펌프·배관·밸브 계수를 생성하고 속도·개도 조합을 따로 샘플링합니다. 설비 생성 시드를 분리하고 근 라벨은 해석해로 계산합니다. **이 실험에는 WHUT 실측 데이터가 들어가지 않습니다.**

### 필요한 모델만 실행

```bash
python pump_ml.py train --initializers gru lstm hybrid --skip-taylor --out artifacts/recurrent.pt
python pump_ml.py benchmark --weights artifacts/recurrent.pt --out artifacts/recurrent_benchmark.csv
```

Taylor 헤드만 비교할 때는 공유 구간 분류기인 Transformer를 함께 학습합니다.

```bash
python pump_ml.py train --initializers transformer --heads mlp ann lstm --out artifacts/taylor.pt
python pump_ml.py benchmark --weights artifacts/taylor.pt --out artifacts/taylor_benchmark.csv
```

논문에서 쓴 세 시드를 동일한 홀드아웃 테스트셋으로 비교하려면 다음처럼 분리 저장합니다.

```bash
for seed in 1234 3407 7777; do
  python pump_ml.py train --seed "$seed" --out "artifacts/pump_${seed}.pt" &&
  python pump_ml.py benchmark --weights "artifacts/pump_${seed}.pt" \
    --test-seed 99173 --out "artifacts/benchmark_${seed}.csv" || break
done
```

## 결과를 읽는 법

- 검증에서는 초기화기별 1순위 구간 적중률과 Taylor 직접예측의 유량 MAE를 집계합니다. 브리지의 기본 모델은 이 검증 지표로 고릅니다.
- 테스트에서는 잔차 통과율, 유한 후보의 raw MAE, 원함수·미분 평가 횟수, 파라미터 수, CPU p50·p95를 기록합니다. 잔차 기준은 `|F(Q)| ≤ 1e-7 m`입니다.
- 원함수 평가에는 최종 독립 검증을 포함합니다. Taylor 방식은 계수 계산 중 구간 중심에서 평가한 값과 세 후보 검증도 집계합니다. Python 벤치마크의 시간에는 모델 추론이 포함되고 Go–Python HTTP 왕복 시간은 제외됩니다.
- Taylor 직접예측은 실패를 그대로 집계합니다. 대시보드는 직접예측이 검증을 통과하지 못하면 이분법으로 전환합니다.
- 현재 이차식에는 해석해가 있으므로 유량 예측의 정확도·속도 기준으로 유지합니다. 함수 평가 횟수가 줄더라도 추론 시간을 포함해 빨라졌는지는 별개입니다.

## 대시보드 연결

새 비교군을 실행하려면 먼저 새 체크포인트를 생성하세요. 기존 패키지에서 생성한 체크포인트도 불러올 수 있으며, 비교표에는 그 파일에 학습된 모델만 표시됩니다.

터미널 1에서 원하는 모델을 고릅니다. 환경변수를 생략하면 검증에서 고른 모델을 로드합니다.

```bash
PUMP_WARM_INITIALIZER=gru PUMP_TAYLOR_HEAD=lstm python model_bridge.py --plugin learned_pump
```

터미널 2에서 Go 서비스를 시작하세요.

```bash
go run . serve -db pump.db -model-url http://127.0.0.1:8091/candidate
```

[대시보드](http://127.0.0.1:8080/)에서 **Warm start + Newton** 또는 **Taylor 후보 검증**을 선택합니다. 다른 파일로 학습했다면 Python 서버 실행에 `PUMP_MODEL_WEIGHTS=/path/to/model.pt`를 추가하세요. `--skip-taylor`로 훈련한 파일은 Warm start에 사용하세요. Go 서비스는 원래 잔차로 후보를 확인하고 필요시 이분법으로 전환합니다.
