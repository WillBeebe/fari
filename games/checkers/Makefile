FARIC ?= build/faric
ENGINE = rules.fari features.fari
PLAY = $(ENGINE) weights.fari opponent.fari
.PHONY: all test train
all: build/checkers.html

build:
	mkdir -p $@

build/faric: FORCE | build
	cd ../../wire && go build -o ../games/checkers/$@ ./cmd/faric
.PHONY: FORCE

build/checkers.html: $(PLAY) scene.fari theme.fari $(FARIC) | build
	cat $(PLAY) scene.fari >build/checkers.fari
	$(FARIC) game build/checkers.fari >build/game.js
	$(FARIC) css theme.fari >build/game.css
	( echo '<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Checkers · Fari Games</title><style>'; cat build/game.css; echo '</style><body><script>'; cat build/game.js; echo '</script></body></html>' ) >$@

train: $(ENGINE) train.fari train.cjs $(FARIC) | build
	cat $(ENGINE) train.fari >build/train.fari
	$(FARIC) game build/train.fari >build/train.cjs
	node train.cjs ./build/train.cjs >build/weights.fari
	cp build/weights.fari weights.fari

score_policy.cjs: score_policy.fari $(FARIC)
	rm -f $@
	$(FARIC) js -format cjs -table -o $@ $<

test: all score_policy.cjs
	cat $(PLAY) fixtures.fari scene.fari >build/test.fari
	$(FARIC) game build/test.fari >build/test.cjs
	node test.cjs
	node --test score_test.cjs

.PHONY: replay
replay: test
	node score.cjs "$(LOG)"
	node replay.cjs "$(LOG)" >build/log.fari
	cat rules.fari build/log.fari replay.fari >build/replay.fari
	$(FARIC) game build/replay.fari >build/replay.js
	$(FARIC) css replay-theme.fari >build/replay.css
	( echo '<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Checkers · Replay</title><style>'; cat build/game.css build/replay.css; echo '</style><body><script>'; cat build/replay.js; echo '</script></body></html>' ) >build/replay.html
