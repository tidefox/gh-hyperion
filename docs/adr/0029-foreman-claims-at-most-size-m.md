# 29. The foreman claims at most Size M

- Status: accepted
- Date: 2026-12-22

## Context

Large slices fail more often, for strong models too, and an unattended lane has no one to
notice it drifting. Routing by Size sent an L or XL item to the `large` model class and let the
foreman run it anyway.

## Decision

- **The cap.** The largest item the foreman may claim is Size M. A claim without `--self`
  passes over an L or XL item, or refuses it when named, and says to split it
  (`hyp board split`) or claim it with `--self`. `--attended` does not lift the cap, and no
  adapter key or flag does.
- **Operator lanes keep L and XL.** `hyp claim --self` takes any Size.
- **Only L and XL are over.** A size other than L or XL, unknown
  ones included, counts as M, as it does for routing and tiers.
- **Routing.** Where Size-to-class routing (`L`/`XL` to `large`) meets this cap, the cap wins:
  Size alone no longer brings a foreman claim to `large`. The `large` class stays for items at
  its floor (architecture, ADR paths, code-owned paths), for escalation, for planning and for
  operator lanes.

## Consequences

- An L or XL item can sit in Ready while lanes are free. The claim output and `hyp brief` name
  it and say what to do.
- The cap trusts Size. An item sized too small is claimed; Size is not checked against the
  predicted paths.
- A lane claimed before the cap runs on unchanged.
