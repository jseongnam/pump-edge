"""Plugin for model_bridge.py. Load the trained checkpoint before serving."""

import os

import torch

from pump_ml import Equation, Learned


torch.set_num_threads(int(os.getenv("PUMP_ML_THREADS", "1")))
checkpoint_path = os.getenv("PUMP_MODEL_WEIGHTS", "artifacts/pump_models.pt")
learner = Learned.load(torch.load(checkpoint_path, map_location="cpu", weights_only=True))
initializer = os.getenv("PUMP_WARM_INITIALIZER", learner.preferred_initializer)
if initializer not in learner.initializers:
    raise ValueError(f"Available warm initializers: {', '.join(learner.initializers)}")
head = os.getenv("PUMP_TAYLOR_HEAD") or learner.preferred
if head is not None and head not in learner.heads:
    raise ValueError(f"Available Taylor heads: {', '.join(learner.heads) or 'none'}")


def candidate(payload):
    equation = Equation(payload["head_intercept_m"], payload["quadratic_coefficient"],
                        payload["max_flow_m3h"])
    equation.check()
    if payload["intent"] == "warm_start":
        return learner.interval_seed(equation, initializer)
    if payload["intent"] == "taylor":
        # The bridge returns the best candidate. Go checks its residual again.
        def evaluate(flow):
            return equation.head - equation.coefficient * flow * flow

        if head is None:
            raise ValueError("Checkpoint does not contain a Taylor head")
        return learner.direct(equation, evaluate, head)
    raise ValueError("Unknown model intent")
