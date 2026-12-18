"""Causal replay for the bundled constant-operating-state demo (2 s cadence)."""
import csv
import math
from pathlib import Path
from statistics import median, mean

rows = list(csv.DictReader((Path(__file__).parent / 'demo/resistance_drift.csv').open()))


def run(scenario, trend):
    b = 0.010
    history, errors = [], []
    for row in rows:
        t = int(row['elapsed_s'])
        if t and t % 120 == 0:
            points = []
            for offset in range(30, 120, 15):
                group = [(q, h) for ts, q, h in history if offset <= ts % 120 < offset + 15]
                if len(group) >= 4:
                    qs, hs = zip(*group)
                    if (max(qs) - min(qs)) / median(qs) <= .05:
                        points.append((offset + 7.5, median(hs) / median(qs)**2))
            if len(points) >= 5:
                base = median(v for _, v in points)
                if abs(base-b) <= .25*b:
                    estimate = base
                    if trend:
                        slope = median((v-u)/(x-y) for i, (x,v) in enumerate(points)
                                       for y,u in points[:i])
                        boundary = median(v+slope*(120-x) for x,v in points)
                        noise = median(abs(v+slope*(120-x)-boundary) for x,v in points)
                        signal = abs(slope)*(points[-1][0]-points[0][0])
                        if signal > 3*noise and abs(boundary-base) <= .05*base and abs(boundary-b) <= .25*b:
                            estimate = boundary
                    b = .35*b + .65*estimate
            history.clear()
        true = float(row['true_b'])
        speed, valve = float(row['speed_ratio']), float(row['valve_opening'])
        def flow(coef):
            return math.sqrt(30*speed**2 / (.020+coef+.005/valve**2))
        q, h = float(row['flow_m3h']), float(row['pipe_head_loss_m'])
        if scenario in ('flat', 'reversal'):
            # Preserve the demo's multiplicative sensor noise.
            new = .010 if scenario == 'flat' else .010+3e-6*min(t, 600-t)
            q *= flow(new)/flow(true)
            h *= new/true*(flow(new)/flow(true))**2
            true = new
        if t >= 120:
            errors.append(abs(flow(b)-flow(true)))
        if 240 <= t < 360:
            if scenario == 'gap':
                continue
            if scenario == 'bias':
                h *= 2
        history.append((t, q, h))
    return mean(errors)


if __name__ == '__main__':
    print('scenario    previous    trend  (flow MAE m3/h)')
    for case in ('drift', 'gap', 'bias', 'flat', 'reversal'):
        print(f'{case:10s} {run(case, False):.6f} {run(case, True):.6f}')
