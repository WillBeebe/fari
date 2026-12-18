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

test: all
	cat $(PLAY) fixtures.fari scene.fari >build/test.fari
	$(FARIC) game build/test.fari >build/test.cjs
	node test.cjs
