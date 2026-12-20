FARIC ?= build/faric
ADDR ?= 127.0.0.1:8080
DATA ?= build/listen.json

.PHONY: all run check clean FORCE

all: build/listen

build/faric: FORCE
	mkdir -p build
	go -C ../../wire build -mod=readonly -o ../web/listen/$@ ./cmd/faric

build/listen: app.fari theme.fari $(FARIC)
	rm -f $@
	$(FARIC) build -o $@ app.fari

check: $(FARIC)
	$(FARIC) check app.fari
	$(FARIC) check theme.fari

run: build/listen
	./build/listen -addr $(ADDR) -data $(DATA)

clean:
	rm -rf build
