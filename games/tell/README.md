# Tell

Pick Sun, Wave or Star. Fari has already made a hidden prediction when the cards appear. Make it miss nine times in twelve picks to win. Try repeating a pattern for a few rounds, then break it. The weights below the score show what Fari trusts next.

Run `make test` with Go and Node. Open `build/Tell.html` in a browser. All gameplay, prediction, learning, presentation and styling come from [Fari](forecast.fari). No server, model service or handwritten gameplay JavaScript is required.

## What survives a restart

The [game compiler](../../wire/fari4/motion/game.go) accepts `durable ledger[128]` for an ordinary numeric vector with explicit storage operations. It restores the vector from browser local storage before `start()`. The generated key includes the game name, vector name and length. `ledgerSave()`, `ledgerClear()` and `ledgerStatus()` return numeric success flags. Clearing zeroes the live array and attempts to remove the saved value. If storage fails the game can still run in memory. A failed removal can leave the old value on disk. Schema version and value limits within the array belong to each game.

The 128 cells hold decaying counts for 40 contexts and three possible outcomes, running scores, a version and three blending weights. The last picks are transient. A fresh instance starts a new round with the learned summaries. Use **Forget history** to reset this game. Keep the same browser profile, site and file location. Storage is local to that browser and subject to its clearing policy. File URL behavior can vary. Use one tab per game because the latest successful save wins. The key is shared by players on the same origin and profile.

## How a forecast is earned

1. Both players lock a choice before the next input. The short-memory player rebuilds its model using at most the last six moves of the current round.
2. Each uses the previous zero, one, two or three symbols as context. More specific counts interpolate with three votes from the shorter context. Counts decay by a factor of 0.94 each time that context occurs. Round boundaries never fabricate transitions.
3. Fari combines the historical distribution, short distribution and equal odds. After scoring, it multiplies each weight by the probability assigned to the actual symbol, normalizes and gives each expert a 2% floor by sharing 6% uniformly. This lets recent evidence gain influence after a switch. The history-only forecast is also recorded as a control.
4. Only then does it count the revealed symbol, save and predict again. The percentages reflect estimated probabilities, not guaranteed outcomes. An adversary with access to the predictions can make Fari miss every time.

## How well it worked

[Benchmark](benchmark.cjs) · [Recorded results](results.json) · [Checks](test.cjs)

64 simulated players per scenario, 32 rounds each, 12 picks per round. Each round creates a fresh machine and restores only its own serialized summaries. All three forecasts get the same events, and each event is scored before learning. Test seeds start at 780113, separate from the initial history-only pilot. The fixed algorithm has no access to the generator or identity. This is a synthetic benchmark of prediction under specific patterns. No human player statistics were collected.

| Pattern | Adaptive Fari | Last six | History only |
|---|---:|---:|---:|
| Same favorite 70% of the time | 67.20% | 56.13% | 68.55% |
| Repeating eight-symbol sequence with 10% random replacements | 74.58% | 31.93% | 75.83% |
| Favorite changes after 16 rounds | 62.96% | 56.25% | 62.33% |
| Uniform random | 33.25% | 33.31% | 33.26% |

On the first round after a switch, history alone got 25.52%, the blend got 43.10% and recent alone got 57.03%. Over the final eight rounds the blend reached 64.65%, versus 57.19% for recent. Stable habits favored long-term memory. On random picks the adaptive log loss of 1.123 was worse than simply assigning one third to each outcome (1.099). Detecting when to abstain from pattern matching is still an open problem. The largest serialized vector measured 2,231 bytes.
