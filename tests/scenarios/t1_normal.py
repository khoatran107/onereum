"""T1: normal run. All nodes finalize the same chain and state hash."""

from harness import scenario

scenario("t1-normal", network={}, count=300)
