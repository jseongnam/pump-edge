"""Matched interval classifiers and interchangeable Taylor regression heads."""

import torch
from torch import nn


INITIALIZERS = {
    "transformer": "Transformer",
    "mlp": "MLP",
    "gru": "BiGRU",
    "lstm": "BiLSTM",
    "hybrid": "Transformer–BiGRU",
}
HEADS = {"mlp": "MLP", "ann": "ANN", "lstm": "LSTM"}


class IntervalTransformer(nn.Module):
    """One token per scalar input and a learned readout token."""

    def __init__(self, bins):
        super().__init__()
        width = 24
        self.project = nn.Linear(1, width)
        self.field = nn.Parameter(torch.empty(1, 4, width))
        nn.init.normal_(self.field, std=.04)
        self.encoder = encoder(width)
        self.readout = nn.Sequential(nn.LayerNorm(width), nn.Linear(width, bins))

    def forward(self, x):
        values = self.project(x.unsqueeze(-1))
        tokens = torch.cat((self.field[:, :1].expand(x.shape[0], -1, -1),
                            values + self.field[:, 1:]), dim=1)
        return self.readout(self.encoder(tokens)[:, 0])


def encoder(width):
    layer = nn.TransformerEncoderLayer(
        d_model=width, nhead=4, dim_feedforward=64, dropout=0,
        activation="gelu", batch_first=True, norm_first=True,
    )
    return nn.TransformerEncoder(layer, num_layers=2, enable_nested_tensor=False)


class RecurrentInitializer(nn.Module):
    """The sequence consists of three ordered equation fields, not a time series."""

    def __init__(self, bins, recurrent, attention=False):
        super().__init__()
        width, hidden = 24, 24
        self.project = nn.Linear(1, width)
        self.field = nn.Parameter(torch.zeros(1, 3, width))
        self.attention = encoder(width) if attention else nn.Identity()
        self.recurrent = recurrent(width, hidden, batch_first=True, bidirectional=True)
        self.readout = nn.Sequential(nn.LayerNorm(2 * hidden), nn.Linear(2 * hidden, bins))

    def forward(self, x):
        values = self.attention(self.project(x.unsqueeze(-1)) + self.field)
        _, states = self.recurrent(values)
        hidden = states[0] if isinstance(states, tuple) else states
        return self.readout(torch.cat((hidden[-2], hidden[-1]), dim=-1))


class TaylorLSTM(nn.Module):
    def __init__(self):
        super().__init__()
        self.recurrent = nn.LSTM(1, 24, batch_first=True)
        self.readout = nn.Linear(24, 1)

    def forward(self, x):
        _, (hidden, _) = self.recurrent(x.unsqueeze(-1))
        return self.readout(hidden[-1]).squeeze(-1).sigmoid()


def interval_model(name, bins):
    if name == "transformer":
        return IntervalTransformer(bins)
    if name == "mlp":
        return nn.Sequential(nn.Linear(3, 64), nn.SiLU(), nn.Linear(64, 64),
                             nn.SiLU(), nn.Linear(64, bins))
    if name == "gru":
        return RecurrentInitializer(bins, nn.GRU)
    if name == "lstm":
        return RecurrentInitializer(bins, nn.LSTM)
    if name == "hybrid":
        return RecurrentInitializer(bins, nn.GRU, attention=True)
    raise ValueError(f"Unknown interval classifier: {name}")


def taylor_model(name):
    if name == "lstm":
        return TaylorLSTM()
    if name not in ("mlp", "ann"):
        raise ValueError(f"Unknown Taylor regressor: {name}")
    layers = []
    for input_width, output_width in ((3, 64), (64, 32)):
        layers.append(nn.Linear(input_width, output_width))
        if name == "ann":
            layers.append(nn.BatchNorm1d(output_width))
        layers.extend((nn.ReLU(), nn.Dropout(.3 if name == "ann" else .2)))
    return nn.Sequential(*layers, nn.Linear(32, 1), nn.Sigmoid(), nn.Flatten(0))


def matched_models(bins, initializers, heads):
    modules = {f"interval_{name}": interval_model(name, bins) for name in initializers}
    modules.update({f"taylor_{name}": taylor_model(name) for name in heads})
    return nn.ModuleDict(modules)


def legacy_models(bins):
    # Checkpoints from the first pump experiment used continuous MLP seeds.
    def regression():
        return nn.Sequential(nn.Linear(3, 32), nn.SiLU(), nn.Linear(32, 32),
                             nn.SiLU(), nn.Linear(32, 1), nn.Sigmoid(), nn.Flatten(0))

    return nn.ModuleDict({
        "interval": IntervalTransformer(bins),
        "linear": nn.Sequential(nn.Linear(3, 1), nn.Sigmoid(), nn.Flatten(0)),
        "taylor_mlp": regression(),
        "seed_mlp": regression(),
    })
