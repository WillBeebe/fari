FARIC ?= build/faric
.PHONY: all test FORCE
all: build/Tell.html
build/faric: FORCE
	mkdir -p build
	cd ../../wire && go build -o ../games/tell/$@ ./cmd/faric
build/Tell.html: forecast.fari scene.fari theme.fari $(FARIC)
	mkdir -p build
	cat forecast.fari scene.fari >build/tell.fari
	$(FARIC) game build/tell.fari >build/tell.cjs
	$(FARIC) css theme.fari >build/tell.css
	( echo '<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Tell · Fari Games</title><style>'; cat build/tell.css; echo '</style><body><script>'; cat build/tell.cjs; echo '</script></body></html>' ) >$@
test: all
	node test.cjs
	node benchmark.cjs >build/results.json
	diff -u results.json build/results.json
