FARIC ?= build/faric
ADDR ?= 127.0.0.1:8080
DATA ?= build/todos.json

.PHONY: all run check clean FORCE

all: build/todo

build/faric: FORCE
	mkdir -p build
	go -C ../../wire build -mod=readonly -o ../web/todo/$@ ./cmd/faric

build/todo: app.fari theme.fari $(FARIC)
	rm -f $@
	$(FARIC) build -o $@ app.fari

check: $(FARIC)
	$(FARIC) check app.fari

run: build/todo
	./build/todo -addr $(ADDR) -data $(DATA)

clean:
	rm -rf build
