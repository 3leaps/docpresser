"""Exercise the eight built load drivers, including invalid-input controls."""

import argparse
import os
import shutil

from bench import commands, invoke, summarize
from workloads import fingerprint, MIB


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--python", required=True)
    args = parser.parse_args()
    sample = b'items:\n  - name: "test"\n    enabled: true\n    count: 5\nnote: |-\n  first\n  second\n'
    digest = fingerprint(
        {
            "note": "first\nsecond",
            "items": [{"count": 5, "name": "test", "enabled": True}],
        }
    )
    for name, cmd in commands(args.python).items():
        cmd[0] = os.path.abspath(shutil.which(cmd[0]) or cmd[0])
        base = cmd + ["--bench-load"]
        for warmups in ("0", "1"):
            result, rss = invoke(base + [warmups, "3"], sample, 15)
            summarize(result, digest, 3, len(sample))
            if rss <= 0:
                raise ValueError(f"{name}: missing RSS")
        for warmups, iterations, data in (
            ("11", "1", sample),
            ("0", "0", sample),
            ("0", "101", sample),
            ("0", "1", b""),
            ("0", "1", sample + b"---\na: 1\n"),
            ("0", "1", b"a: ["),
            ("0", "1", sample + b"#" + b"x" * (8 * MIB)),
        ):
            try:
                invoke(base + [warmups, iterations], data, 15)
            except ValueError as error:
                if not str(error).startswith(("exit 1:", "exit 2:")):
                    raise
            else:
                raise ValueError(
                    f"{name}: expected rejection with counts {warmups}/{iterations}, size {len(data)}"
                )
        print(name, "passed")


if __name__ == "__main__":
    main()
