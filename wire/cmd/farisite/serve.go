package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/WillBeebe/fari/wire/internal/player"
)

func runServe(args []string, stdout io.Writer) error {
	flags := flag.NewFlagSet("farisite serve", flag.ContinueOnError)
	port := flags.Int("port", 8766, "loopback port")
	site := flags.String("site", "", "site directory containing dist")
	if err := flags.Parse(args); err != nil {
		return err
	}
	root, err := resolveSiteRoot(*site)
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /player/speech", localSpeech)
	mux.HandleFunc("POST /player/trace", localTrace)
	files := http.FileServer(http.Dir(filepath.Join(root, "dist")))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/player/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		files.ServeHTTP(w, r)
	}))
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	fmt.Fprintf(stdout, "Serving Fari at http://%s/player/\n", addr)
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	return server.ListenAndServe()
}

// Execute exactly the same bounded evaluator as the WebAssembly player.
func localTrace(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "Expected JSON", http.StatusUnsupportedMediaType)
		return
	}
	var request struct {
		Source   string `json:"source"`
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512*1024)).Decode(&request); err != nil {
		http.Error(w, "Invalid trace request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(player.Trace([]byte(request.Source), request.Decision))
}

func localSpeech(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Content-Type") != "application/json" {
		http.Error(w, "Expected JSON", http.StatusUnsupportedMediaType)
		return
	}
	var request struct {
		Text  string `json:"text"`
		Voice string `json:"voice"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&request); err != nil || len(request.Text) == 0 || len(request.Text) > 2048 {
		http.Error(w, "Expected 1–2048 bytes of text", http.StatusBadRequest)
		return
	}
	voice := "slt"
	if request.Voice == "b" {
		voice = "rms"
	}
	file, err := os.CreateTemp("", "fari-speech-*.txt")
	if err != nil {
		http.Error(w, "Speech unavailable", http.StatusServiceUnavailable)
		return
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(request.Text)
	closeErr := file.Close()
	if err != nil || closeErr != nil {
		http.Error(w, "Speech unavailable", http.StatusServiceUnavailable)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	output, err := os.CreateTemp("", "fari-speech-*.wav")
	if err != nil {
		http.Error(w, "Speech unavailable", http.StatusServiceUnavailable)
		return
	}
	defer os.Remove(output.Name())
	output.Close()
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-v", "error", "-y", "-f", "lavfi", "-i",
		"flite=textfile="+file.Name()+":voice="+voice, output.Name())
	if err := cmd.Run(); err != nil {
		http.Error(w, "Local speech requires FFmpeg with flite", http.StatusServiceUnavailable)
		return
	}
	audio, err := os.ReadFile(output.Name())
	if err != nil {
		http.Error(w, "Speech unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(audio)
}
