# Checkers

Run `make` in this directory and open `build/checkers.html` in a browser. Go builds faric. The resulting page works offline with no installation, external requests, or model service. Choose **New game** for either side against Ember or a two-player game on one device.

The build joins the Fari source fragments in dependency order. The game, controls, opponent, training algorithm and stylesheet are Fari. A static HTML wrapper embeds the compiler outputs. Only tests and the offline training driver use Node.js.

- `rules.fari` implements English draughts. Red goes first, men jump forward, captures are compulsory, and promotion ends the turn. The game automatically draws on the third occurrence with the same side to move or 40 turns each without a capture or man moving. Undo restores the previous human turn, including a whole capture sequence. The last 256 turn starts are retained.
- `features.fari` describes a position with signed counts for men, kings, advancement, center, home row, edges and central kings.
- `train.fari` samples 16 positions per game and fits logistic regression by stochastic gradient descent. A seeded exploratory policy plays against itself, using noisy hand-set scores and 25% random moves. Draws and games capped at 120 turns have target 0.5. The seven coefficients in `weights.fari` are the entire trained model.
- `opponent.fari` uses those scores with a shallow search of legal replies, including a further jump if available. It re-evaluates after each jump. It is designed for casual play. Playing strength has not been rated.
- `scene.fari` and `theme.fari` declare the interface and responsive styles.

Run `make test` for headless rules and full games. Run `make train` to reproduce the weights from 1,800 games, then `make` to rebuild with them. The training driver reports outcomes with 1 for red, -1 for ivory, 3 for draws and 0 for the training cutoff.
