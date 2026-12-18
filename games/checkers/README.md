# Checkers

Run `make` in this directory and open `build/checkers.html` in a browser. Go builds faric. The resulting page works offline with no installation, external requests, or model service. Choose **New game** for either side against Ember or a two-player game on one device.

The build joins the Fari source fragments in dependency order. The game, controls, opponent, training algorithm and stylesheet are Fari. A static HTML wrapper embeds the compiler outputs. Only tests and the offline training driver use Node.js.

- `rules.fari` implements English draughts. Red goes first, men jump forward, captures are compulsory, and promotion ends the turn. The game automatically draws on the third occurrence with the same side to move or 40 turns each without a capture or man moving. Undo restores the previous human turn, including a whole capture sequence. The last 256 turn starts are retained.
- `features.fari` describes a position with signed counts for men, kings, advancement, center, home row, edges and central kings.
- `train.fari` samples 16 positions per game and fits logistic regression by stochastic gradient descent. A seeded exploratory policy plays against itself, using noisy hand-set scores and 25% random moves. Draws and games capped at 120 turns have target 0.5. The seven coefficients in `weights.fari` are the entire trained model.
- `opponent.fari` uses those scores with a shallow search of legal replies, including a further jump if available. It re-evaluates after each jump. It is designed for casual play. Playing strength has not been rated.
- `scene.fari` and `theme.fari` declare the interface and responsive styles.

Run `make test` for headless rules and full games. Run `make train` to reproduce the weights from 1,800 games, then `make` to rebuild with them. The training driver reports outcomes with 1 for red, -1 for ivory, 3 for draws and 0 for the training cutoff.

## Decision matches

Run `make test` first. The optional Node 22+ evaluation tools stay outside the browser build. They use the compiled game to enforce rules. Try an offline control with `node arena.cjs random 4 build/control.jsonl`. To play through Ada, set `ADA_API_KEY` in the environment and run either command.

```sh
node arena.cjs gemini 4 build/gemini.jsonl
node arena.cjs jev 4 build/jev.jsonl
node score.cjs build/gemini.jsonl
node score.cjs build/jev.jsonl
```

Each run creates a new log and refuses to overwrite an existing one. The live runs send only checkers state and shuffled legal choices to Ada's Decisions endpoint. The model must match the requested ID. A single forced move needs no inference. The host stops before another call after 300 requests or $0.25 in reported charges. This is a spending stop, not a provider-enforced budget. A timeout can retry once, and the elapsed time includes the first attempt. No fallback plays on the model's behalf.

The first pair starts from the standard board. The second pair starts after e3-d4. Each model plays both sides of each opening. Timing for the local opponent measures the headless Fari move, including application of the move. Remote timing covers the HTTP round trip through decoding the answer. Both exclude forced moves and the browser animation delay.

The offline scorer checks each recorded move and final result. On every non-forced API turn it also asks Ember what it would play from that position. The greedy comparison uses just the learned weights to rank single legal moves, choosing the first maximum without reply search. A separate alpha-beta search ranks all options five completed turns ahead, including multi-jumps. Its material evaluation values a man at 1 and a king at 1.75, with terminal outcomes taking priority. When every choice has equal value the scorer reports a tie and excludes the position from agreement counts. Any top-scoring option earns credit. This measures agreement with a limited referee. Neither human strength nor perfect play is established by a short match.

After a match, run `make replay LOG=build/gemini.jsonl` (or use the Jev log). This verifies the log, prints the comparisons and compiles `build/replay.html`. Open it offline to play, pause, step backward or forward, and switch between games. The viewer reconstructs each position from the original moves. Timing labels report the recorded latency. Playback uses a constant 700 ms interval for readability.
