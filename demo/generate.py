"""Generate deterministic cooling-loop telemetry with gradual resistance drift."""

import csv
import math
import random
from pathlib import Path

DESTINATION = Path(__file__).with_name("resistance_drift.csv")


def main():
    randomizer = random.Random(731)
    speed, valve = 0.9, 0.8
    with DESTINATION.open("w", newline="", encoding="utf-8") as output:
        writer = csv.writer(output, lineterminator="\n")
        writer.writerow(["elapsed_s", "speed_ratio", "valve_opening", "flow_m3h",
                         "pipe_head_loss_m", "true_b"])
        for elapsed in range(0, 601, 2):
            true_b = 0.010 + 0.000003 * elapsed
            true_flow = math.sqrt(30 * speed**2 / (0.020 + true_b + 0.005 / valve**2))
            measured_flow = true_flow + randomizer.gauss(0, 0.035)
            measured_head = true_b * true_flow**2 + randomizer.gauss(0, 0.012)
            writer.writerow([elapsed, speed, valve, f"{measured_flow:.6f}",
                             f"{measured_head:.6f}", f"{true_b:.8f}"])


if __name__ == "__main__":
    main()
