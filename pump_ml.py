"""Train and compare pump solvers on synthetic, system-disjoint operating points."""

import argparse
import csv
import json
import math
import time
from dataclasses import dataclass
from pathlib import Path

import numpy as np
import torch
from torch import nn
from torch.utils.data import DataLoader, TensorDataset

from pump_architectures import HEADS, INITIALIZERS, legacy_models, matched_models

HEAD_SCALE = 30.0
COEFFICIENT_SCALE = 0.04
FLOW_SCALE = 80.0
TOLERANCE = 1e-7  # m of head, same as the Go service


@dataclass(frozen=True)
class Equation:
    head: float
    coefficient: float
    max_flow: float

    def check(self):
        values = (self.head, self.coefficient, self.max_flow)
        if not all(math.isfinite(value) and value > 0 for value in values):
            raise ValueError("Expected positive finite equation parameters")
        if self.head >= self.coefficient * self.max_flow**2:
            raise ValueError("No interior positive root in the flow range")

    def features(self):
        scaled = (
            self.head / HEAD_SCALE,
            self.coefficient / COEFFICIENT_SCALE,
            self.max_flow / FLOW_SCALE,
        )
        return [math.log(value) for value in scaled]


def make_split(systems, cases, seed):
    """A system is a pump/pipe/valve configuration, shared only within a split."""
    rng = np.random.default_rng(seed)
    equations = []
    for _ in range(systems):
        head0 = rng.uniform(22, 39)
        pump_a = rng.uniform(.013, .028)
        pipe_b = rng.uniform(.005, .021)
        valve_b = rng.uniform(.0025, .009)
        max_flow = rng.uniform(52, 96)
        for speed, valve in zip(rng.uniform(.25, 1, cases), rng.uniform(.18, 1, cases)):
            head = head0 * speed**2
            coefficient = pump_a + pipe_b + valve_b / valve**2
            if head < coefficient * max_flow**2:
                equations.append(Equation(float(head), float(coefficient), float(max_flow)))
    return equations


def data(equations, bins):
    raw = np.asarray([(e.head, e.coefficient, e.max_flow) for e in equations], dtype=np.float64)
    head, k, max_flow = raw.T
    root = np.sqrt(head / k)
    fraction = root / max_flow
    index = np.minimum((fraction * bins).astype(np.int64), bins - 1)
    center = (index + .5) * max_flow / bins
    half = max_flow / (2 * bins)
    taylor = np.stack((head - k * center**2, -2 * k * center * half, -k * half**2), axis=1) / HEAD_SCALE
    position = np.clip((fraction * bins - index), 0, 1)
    def tensor(values):
        return torch.as_tensor(values, dtype=torch.float32)
    return TensorDataset(
        tensor([e.features() for e in equations]), torch.from_numpy(index),
        tensor(taylor), tensor(position),
    )


def fit(model, loaders, input_column, output_column, objective, epochs, patience, device, name):
    optimizer = torch.optim.AdamW(model.parameters(), lr=.002, weight_decay=1e-4)
    best_loss = math.inf
    best_state = None
    stalled = 0
    for epoch in range(1, epochs + 1):
        model.train()
        for batch in loaders[0]:
            x, y = batch[input_column].to(device), batch[output_column].to(device)
            optimizer.zero_grad(set_to_none=True)
            loss = objective(model(x), y)
            loss.backward()
            optimizer.step()
        model.eval()
        total = count = 0
        with torch.inference_mode():
            for batch in loaders[1]:
                x, y = batch[input_column].to(device), batch[output_column].to(device)
                total += objective(model(x), y).item() * len(y)
                count += len(y)
        validation = total / count
        if validation < best_loss:
            best_loss = validation
            best_state = {key: value.detach().cpu().clone() for key, value in model.state_dict().items()}
            stalled = 0
        else:
            stalled += 1
        if epoch % 25 == 0:
            print(f"{name:18s} epoch={epoch} validation_loss={validation:.6g} stalled={stalled}", flush=True)
        if stalled >= patience:
            break
    model.load_state_dict(best_state)
    print(f"{name:14s} validation_loss={best_loss:.6g} epochs={epoch}", flush=True)


class Oracle:
    def __init__(self, equation):
        self.equation = equation
        self.calls = 0
        self.derivatives = 0

    def __call__(self, q):
        self.calls += 1
        return self.equation.head - self.equation.coefficient * q * q

    def derivative(self, q):
        self.derivatives += 1
        return -2 * self.equation.coefficient * q


class Learned:
    def __init__(self, model, bins, top_k, preferred, initializers, heads, preferred_initializer, legacy=False):
        self.model = model.eval()
        self.bins = bins
        self.top_k = top_k
        self.preferred = preferred
        self.initializers = initializers
        self.heads = heads
        self.preferred_initializer = preferred_initializer
        self.legacy = legacy

    @classmethod
    def load(cls, checkpoint):
        bins, top_k = checkpoint["bins"], checkpoint["top_k"]
        if checkpoint["format"] == 1:
            model = legacy_models(bins)
            model.load_state_dict(checkpoint["state_dict"])
            return cls(model, bins, top_k, checkpoint["preferred_head"],
                       ["transformer", "mlp"], ["linear", "taylor_mlp"], "transformer", legacy=True)
        if checkpoint["format"] != 2:
            raise ValueError("Unsupported checkpoint format")
        initializers, heads = checkpoint["initializers"], checkpoint["heads"]
        model = matched_models(bins, initializers, heads)
        model.load_state_dict(checkpoint["state_dict"])
        return cls(model, bins, top_k, checkpoint["preferred_head"], initializers, heads,
                   checkpoint["preferred_initializer"])

    def interval_key(self, name):
        return "interval" if self.legacy else f"interval_{name}"

    @torch.inference_mode()
    def interval_indices(self, equation, top_k, initializer="transformer"):
        if initializer not in self.initializers:
            raise ValueError(f"Checkpoint does not contain initializer {initializer}")
        x = torch.tensor([equation.features()], dtype=torch.float32)
        return self.model[self.interval_key(initializer)](x)[0].topk(top_k).indices.tolist()

    @torch.inference_mode()
    def interval_seed(self, equation, initializer=None):
        name = initializer or self.preferred_initializer
        if name not in self.initializers:
            raise ValueError(f"Checkpoint does not contain initializer {name}")
        if self.legacy and name == "mlp":
            x = torch.tensor([equation.features()], dtype=torch.float32)
            return self.model["seed_mlp"](x).item() * equation.max_flow
        index = self.interval_indices(equation, 1, name)[0]
        return (index + .5) * equation.max_flow / self.bins

    def head_key(self, name):
        if name not in self.heads:
            raise ValueError(f"Checkpoint does not contain Taylor head {name}")
        return name if self.legacy else f"taylor_{name}"

    @torch.inference_mode()
    def direct(self, equation, f, head):
        indices = self.interval_indices(equation, self.top_k)
        width = equation.max_flow / self.bins
        half = width / 2
        centers = [(index + .5) * width for index in indices]
        k = equation.coefficient
        features = [[f(center) / HEAD_SCALE, -2 * k * center * half / HEAD_SCALE,
                     -k * half**2 / HEAD_SCALE] for center in centers]
        positions = self.model[self.head_key(head)](torch.tensor(features, dtype=torch.float32)).tolist()
        candidates = [(index + position) * width for index, position in zip(indices, positions)]
        return min(candidates, key=lambda candidate: abs(f(candidate)))


def bisection(equation, f):
    low, high = 0.0, equation.max_flow
    if f(low) < 0 or f(high) > 0:
        return math.nan
    for _ in range(100):
        middle = (low + high) / 2
        residual = f(middle)
        if abs(residual) <= TOLERANCE:
            return middle
        if residual > 0:
            low = middle
        else:
            high = middle
    return middle


def safeguarded_newton(equation, f, seed):
    low, high = 0.0, equation.max_flow
    if f(low) < 0 or f(high) > 0:
        return math.nan
    q = min(high, max(low, seed))
    for _ in range(60):
        residual = f(q)
        if abs(residual) <= TOLERANCE:
            return q
        if residual > 0:
            low = q
        else:
            high = q
        slope = f.derivative(q)
        proposal = q - residual / slope if slope != 0 else math.nan
        q = proposal if low < proposal < high else (low + high) / 2
    return q


def analytic(equation, f):
    return math.sqrt(equation.head / equation.coefficient)


def run_case(equation, solve):
    started = time.perf_counter_ns()
    f = Oracle(equation)
    root = solve(equation, f)
    residual = abs(f(root)) if math.isfinite(root) and 0 <= root <= equation.max_flow else math.inf
    elapsed = (time.perf_counter_ns() - started) / 1000
    reference = math.sqrt(equation.head / equation.coefficient)
    return abs(root - reference), residual, f.calls, f.derivatives, elapsed


def train(options):
    torch.manual_seed(options.seed)
    device = torch.device(options.device)
    train_cases = make_split(options.train_systems, options.cases, options.seed)
    validation = make_split(options.validation_systems, options.cases, options.seed + 1)
    initializers = list(dict.fromkeys(options.initializers))
    heads = [] if options.skip_taylor else list(dict.fromkeys(options.heads))
    trained = matched_models(options.bins, initializers, heads).to(device)
    tasks = [(f"interval_{name}", 0, 1, nn.CrossEntropyLoss()) for name in initializers]
    tasks.extend((f"taylor_{name}", 2, 3, nn.SmoothL1Loss(beta=.1)) for name in heads)
    train_data, valid_data = data(train_cases, options.bins), data(validation, options.bins)
    if "ann" in heads and len(train_data) < 2:
        raise ValueError("ANN BatchNorm needs at least two training cases")
    for name, source, target, objective in tasks:
        loaders = (
            DataLoader(train_data, batch_size=options.batch, shuffle=True,
                       drop_last="ann" in heads and len(train_data) % options.batch == 1,
                       generator=torch.Generator().manual_seed(options.seed)),
            DataLoader(valid_data, batch_size=options.batch),
        )
        fit(trained[name], loaders, source, target, objective,
            options.epochs, options.patience, device, name)
    destination = Path(options.out)
    destination.parent.mkdir(parents=True, exist_ok=True)
    trained = trained.cpu().eval()
    features, targets = valid_data.tensors[:2]
    with torch.inference_mode():
        accuracy = {}
        for name in initializers:
            guesses = torch.cat([trained[f"interval_{name}"](chunk).argmax(dim=-1)
                                 for chunk in features.split(options.batch)])
            accuracy[name] = (guesses == targets).float().mean().item()
    preferred_initializer = max(accuracy, key=accuracy.get)
    predictor = Learned(trained, options.bins, options.top_k, None, initializers, heads, preferred_initializer)
    # Select using novel validation systems. All heads use the same Transformer.
    errors = {}
    for head in heads:
        errors[head] = float(np.mean([run_case(e, lambda eq, f: predictor.direct(eq, f, head))[0]
                                     for e in validation]))
    checkpoint = {
        "format": 2, "bins": options.bins, "top_k": options.top_k,
        "initializers": initializers, "heads": heads,
        "seed": options.seed, "cases_per_system": options.cases,
        "max_epochs": options.epochs, "patience": options.patience,
        "train_systems": options.train_systems, "validation_systems": options.validation_systems,
        "preferred_initializer": preferred_initializer,
        "preferred_head": min(errors, key=errors.get) if errors else None,
        "validation_interval_top1": accuracy, "validation_direct_mae_m3h": errors,
        "state_dict": trained.state_dict(),
    }
    torch.save(checkpoint, destination)
    print(json.dumps({"checkpoint": str(destination), "train_examples": len(train_cases),
                      "validation_examples": len(validation), "preferred_head": checkpoint["preferred_head"],
                      "preferred_initializer": preferred_initializer,
                      "validation_interval_top1": accuracy, "validation_direct_mae_m3h": errors}, indent=2))


def benchmark(options):
    metadata = torch.load(options.weights, map_location="cpu", weights_only=True)
    trained = Learned.load(metadata)
    test_seed = metadata["seed"] + 2 if options.test_seed is None else options.test_seed
    if test_seed in (metadata["seed"], metadata["seed"] + 1):
        raise ValueError("Test seed must differ from training and validation seeds")
    equations = make_split(options.systems, options.cases, test_seed)
    methods = {
        "Analytic": analytic,
        "Bisection": bisection,
        "Newton midpoint": lambda e, f: safeguarded_newton(e, f, e.max_flow / 2),
    }
    parameters = {}

    def count(key):
        return sum(value.numel() for value in trained.model[key].parameters())

    for name in trained.initializers:
        label = f"{INITIALIZERS[name]} + Newton"
        methods[label] = lambda e, f, name=name: safeguarded_newton(e, f, trained.interval_seed(e, name))
        key = "seed_mlp" if trained.legacy and name == "mlp" else trained.interval_key(name)
        parameters[label] = count(key)
    for name in trained.heads:
        head_label = name.removeprefix("taylor_").upper() if trained.legacy else HEADS[name]
        label = f"Transformer + Taylor {head_label}"
        methods[label] = lambda e, f, name=name: trained.direct(e, f, name)
        parameters[label] = count(trained.interval_key("transformer")) + count(trained.head_key(name))
        refined = label + " + Newton"
        methods[refined] = lambda e, f, name=name: safeguarded_newton(e, f, trained.direct(e, f, name))
        parameters[refined] = parameters[label]
    for solve in methods.values():
        for equation in equations[:min(20, len(equations))]:
            run_case(equation, solve)
    summary = []
    for name, solve in methods.items():
        error, residual, calls, derivatives, elapsed = np.array([run_case(e, solve) for e in equations]).T
        valid = residual <= TOLERANCE
        finite = np.isfinite(error)
        summary.append({
            "method": name, "n": len(equations), "accepted": int(valid.sum()),
            "parameters": parameters.get(name, 0), "test_seed": test_seed,
            "verified_pct": float(valid.mean() * 100),
            "raw_mae_m3h": float(error[finite].mean()) if finite.any() else "",
            "finite_candidates": int(finite.sum()),
            "mean_nf": float(calls.mean()), "mean_ndf": float(derivatives.mean()),
            "p50_us": float(np.median(elapsed)), "p95_us": float(np.percentile(elapsed, 95)),
        })
    target = Path(options.out)
    target.parent.mkdir(parents=True, exist_ok=True)
    with target.open("w", encoding="utf-8", newline="") as output:
        writer = csv.DictWriter(output, fieldnames=list(summary[0]))
        writer.writeheader()
        writer.writerows(summary)
    print(f"CPU benchmark, {len(equations)} cases, |F(Q)| <= {TOLERANCE:g} m")
    print(f"{'Method':30s} {'Verified':>9s} {'MAE m³/h':>11s} {'Nf':>7s} {'Ndf':>7s} {'p95 μs':>9s}")
    for row in summary:
        mae = f"{row['raw_mae_m3h']:.5g}" if row["raw_mae_m3h"] != "" else "—"
        print(f"{row['method']:30s} {row['verified_pct']:8.2f}% {mae:>11} "
              f"{row['mean_nf']:7.2f} {row['mean_ndf']:7.2f} {row['p95_us']:9.2f}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    training = commands.add_parser("train")
    training.add_argument("--out", default="artifacts/pump_models.pt")
    training.add_argument("--train-systems", type=int, default=192)
    training.add_argument("--validation-systems", type=int, default=48)
    training.add_argument("--cases", type=int, default=48)
    training.add_argument("--bins", type=int, default=24)
    training.add_argument("--top-k", type=int, default=3)
    training.add_argument("--seed", type=int, default=23)
    training.add_argument("--batch", type=int, default=128)
    training.add_argument("--epochs", type=int, default=1000, help="maximum epochs per model (default: 1000)")
    training.add_argument("--patience", type=int, default=100,
                          help="epochs without validation improvement before stopping (default: 100)")
    training.add_argument("--device", default="cpu")
    training.add_argument("--initializers", nargs="+", choices=list(INITIALIZERS), default=list(INITIALIZERS))
    training.add_argument("--heads", nargs="+", choices=list(HEADS), default=list(HEADS))
    training.add_argument("--skip-taylor", action="store_true", help="train interval initializers only")
    testing = commands.add_parser("benchmark")
    testing.add_argument("--weights", default="artifacts/pump_models.pt")
    testing.add_argument("--out", default="artifacts/benchmark.csv")
    testing.add_argument("--systems", type=int, default=48)
    testing.add_argument("--cases", type=int, default=32)
    testing.add_argument("--test-seed", type=int, help="use the same held-out set across runs")
    for command in (training, testing):
        command.add_argument("--threads", type=int, default=2)
    options = parser.parse_args()
    if options.threads < 1 or options.cases < 1:
        parser.error("threads and cases must be positive")
    torch.set_num_threads(options.threads)
    if options.command == "train":
        if min(options.train_systems, options.validation_systems, options.epochs, options.patience, options.batch) < 1:
            parser.error("training sizes, epochs, and patience must be positive")
        if not 2 <= options.bins <= 256 or not 1 <= options.top_k <= options.bins:
            parser.error("require 2 <= bins <= 256 and 1 <= top-k <= bins")
        if not options.skip_taylor:
            if "transformer" not in options.initializers:
                parser.error("Taylor heads require the Transformer. Include transformer or use --skip-taylor")
            if "ann" in options.heads and options.batch < 2:
                parser.error("ANN BatchNorm needs a batch size of at least two")
        train(options)
    else:
        if options.systems < 1:
            parser.error("systems must be positive")
        benchmark(options)


if __name__ == "__main__":
    main()
