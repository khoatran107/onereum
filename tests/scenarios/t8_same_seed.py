"""T8: same keys and signed transactions, run twice. Same finalized transactions and state hash.

Timestamps and batching differ between runs, so the two runs are compared by finalized
transactions and state root, not byte for byte.
"""

from harness import check, finish, run

NAME = "t8-same-seed"

runs = []
for attempt in (1, 2):  # Same config folder, keys and signed transactions both times.
    print(f"-- run {attempt}")
    runs.append(run(NAME, timeout=120))

(root1, txs1), (root2, txs2) = runs
check(sorted(txs1) == sorted(txs2), "both runs finalized the same signed transactions")
check(root1 == root2, f"both runs ended with the same state root {root1[:16]}...")

finish(NAME)
