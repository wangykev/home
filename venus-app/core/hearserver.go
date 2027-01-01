package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Starting Whisper for each sentence takes longer than understanding it, so
// virtual mode keeps one running. Looking at 15 seconds of sound is enough for
// this much. Longer speech needs the full 30.
const shortSpeech = 14 * 16000 * 2

type whisperServer struct {
	url     string
	start   func() error
	mu      sync.Mutex
	failed  time.Time
	process atomic.Pointer[os.Process]
}

// whisperNearby returns nil unless whisper-server is installed beside whisper-cli.
func whisperNearby(model string) *whisperServer {
	path, err := exec.LookPath("whisper-cli")
	if err != nil {
		return nil
	}
	path = behindShim(path)
	program := filepath.Join(filepath.Dir(path), "whisper-server"+filepath.Ext(path))
	if !fileThere(program) || !fileThere(model) {
		return nil
	}
	// A free port, because recordings must not reach some other program.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil
	}
	addr := l.Addr().String()
	l.Close()
	host, port, _ := strings.Cut(addr, ":")
	s := &whisperServer{url: "http://" + addr}
	s.start = func() error {
		// Beams of 5 are whisper-cli's default. Without them it hears words wrong.
		args := append([]string{"-m", model, "-l", "en", "-nt", "-ng", "-bs", "5", "-bo", "5", "--host", host, "--port", port}, quickWhisper(nil)...)
		cmd := exec.Command(program, args...)
		if err := cmd.Start(); err != nil {
			return err
		}
		fullSpeed(cmd.Process)
		endWithCore(cmd.Process)
		go cmd.Wait()
		s.process.Store(cmd.Process)
		return nil
	}
	return s
}

func (s *whisperServer) stop() {
	if p := s.process.Load(); p != nil {
		p.Kill()
	}
}

func (s *whisperServer) ask(ctx context.Context, pcm []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, _ := form.CreateFormFile("file", "speech.wav")
	part.Write(wave(pcm))
	form.WriteField("response_format", "text")
	form.Close()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url+"/inference", &body)
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", form.FormDataContentType())
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	text, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if err != nil {
		return "", err
	}
	if res.StatusCode != http.StatusOK || strings.HasPrefix(strings.TrimSpace(string(text)), `{"error"`) {
		return "", errors.New("whisper-server refused the recording")
	}
	return strings.Join(strings.Fields(string(text)), " "), nil
}

// wake starts the server and waits until it understands silence.
func (s *whisperServer) wake() {
	if !s.mu.TryLock() {
		return
	}
	defer s.mu.Unlock()
	if time.Since(s.failed) < time.Minute {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	quiet := make([]byte, 32000)
	if _, err := s.ask(ctx, quiet); err == nil {
		return
	}
	if err := s.start(); err == nil {
		for ctx.Err() == nil {
			if _, err := s.ask(ctx, quiet); err == nil {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		s.stop()
	}
	s.failed = time.Now()
	log.Print("Whisper couldn't stay running, so it starts for each sentence, which is slower.")
}

// or uses the server when it can, and otherwise once.
func (s *whisperServer) or(once transcriber) transcriber {
	return func(ctx context.Context, pcm []byte) (string, error) {
		if len(pcm) < shortSpeech {
			text, err := s.ask(ctx, pcm)
			if err == nil || ctx.Err() != nil {
				return text, err
			}
			go s.wake()
		}
		return once(ctx, pcm)
	}
}
